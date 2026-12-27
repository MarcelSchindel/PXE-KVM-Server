package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

type env struct {
	t    *testing.T
	s    *Server
	web  *httptest.Server
	boot *httptest.Server
	c    *http.Client
	ck   string
}

func setup(t *testing.T) *env {
	cfg := &Config{DataDir: t.TempDir(), LibDir: t.TempDir(), HTTPS: ":8443", HTTP: ":80", Host: "10.0.0.1",
		WebFiles: fstest.MapFS{"index.html": {Data: []byte("<html>")}}}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, s: s, web: httptest.NewTLSServer(s.webHandler()), boot: httptest.NewServer(s.bootHandler())}
	e.c = e.web.Client()
	t.Cleanup(func() { e.web.Close(); e.boot.Close(); s.db.Close() })
	return e
}

func (e *env) do(ck, method, path string, body any, hdr ...string) (int, map[string]any, *http.Response) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, e.web.URL+path, bytes.NewReader(b))
	if ck != "" {
		r.Header.Set("Cookie", cookieName+"="+ck)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := e.c.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	return resp.StatusCode, m, resp
}

func (e *env) ok(method, path string, body any) map[string]any {
	e.t.Helper()
	c, m, _ := e.do(e.ck, method, path, body)
	if c >= 300 {
		e.t.Fatalf("%s %s: %d %v", method, path, c, m)
	}
	return m
}

func cookie(r *http.Response) string {
	for _, c := range r.Cookies() {
		if c.Name == cookieName {
			return c.Value
		}
	}
	return ""
}

func (e *env) init() {
	e.t.Helper()
	c, m, r := e.do("", "POST", "/api/setup", map[string]string{"code": e.s.prepareSetup(), "name": "marcel", "password": "langes-passwort"})
	if c != 204 {
		e.t.Fatal(c, m)
	}
	e.ck = cookie(r)
}

func (e *env) get(path string) string {
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Get(e.boot.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return fmt.Sprint(r.StatusCode, " ", string(b))
}

func TestCrypt(t *testing.T) {
	// Vergleichswert von openssl passwd -6
	if h := sha512Crypt("Hello world!", "saltstring"); h != "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1" {
		t.Error(h)
	}
	for _, pw := range []string{"x", "geheim-ß€", strings.Repeat("lang", 30)} {
		out, err := exec.Command("openssl", "passwd", "-6", "-salt", "abcd1234", pw).Output()
		if err == nil && strings.TrimSpace(string(out)) != sha512Crypt(pw, "abcd1234") {
			t.Errorf("weicht von openssl ab: %q", pw)
		}
	}
	// RFC 6238, Schlüssel "12345678901234567890", Zeit 59
	if c := totpAt("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 1); c != "287082" {
		t.Error(c)
	}
}

func TestAuth(t *testing.T) {
	e := setup(t)
	if c, _, _ := e.do("", "POST", "/api/setup", map[string]string{"code": "falsch", "name": "marcel", "password": "langes-passwort"}); c != 403 {
		t.Fatal("falscher Einrichtungscode:", c)
	}
	e.init()
	if c, _, _ := e.do("", "POST", "/api/setup", map[string]string{"code": "", "name": "zwei", "password": "langes-passwort"}); c != 403 {
		t.Fatal("zweite Einrichtung:", c)
	}
	// Ohne Anmeldung ist nichts erreichbar.
	for _, p := range []string{"/api/machines", "/api/images", "/api/users", "/api/settings/pxe", "/api/events", "/api/audit", "/api/proxmox/vms"} {
		if c, _, _ := e.do("", "GET", p, nil); c != 401 {
			t.Errorf("%s ohne Anmeldung: %d", p, c)
		}
	}
	if c, _, _ := e.do(e.ck, "POST", "/api/machines", map[string]string{"name": "x", "console": "none"}, "Origin", "https://boese.example"); c != 403 {
		t.Error("fremde Seite:", c)
	}
	e.ok("POST", "/api/users", map[string]string{"name": "gast", "password": "langes-passwort", "role": "viewer"})
	_, _, r := e.do("", "POST", "/api/login", map[string]string{"name": "gast", "password": "langes-passwort"})
	gast := cookie(r)
	id := e.ok("POST", "/api/machines", map[string]any{"name": "pc1", "console": "none", "mac": "52-54-00-00-00-01"})["id"]
	if c, _, _ := e.do(gast, "GET", "/api/machines", nil); c != 200 {
		t.Error("Betrachter darf lesen:", c)
	}
	for _, x := range [][2]string{{"POST", "/api/machines"}, {"DELETE", fmt.Sprintf("/api/machines/%v", id)}, {"POST", fmt.Sprintf("/api/machines/%v/power", id)},
		{"POST", fmt.Sprintf("/api/machines/%v/install", id)}, {"POST", fmt.Sprintf("/api/machines/%v/media", id)}, {"POST", fmt.Sprintf("/api/machines/%v/vnc", id)},
		{"GET", fmt.Sprintf("/api/machines/%v/ssh", id)}, {"GET", "/api/users"}, {"PUT", "/api/images/upload"}, {"PUT", "/api/settings/pxe"}, {"GET", "/api/settings/proxmox"}} {
		if c, _, _ := e.do(gast, x[0], x[1], map[string]string{}); c != 403 {
			t.Errorf("Betrachter %s %s: %d", x[0], x[1], c)
		}
	}
	// Zwei-Faktor
	sec := e.ok("POST", "/api/me/totp", map[string]string{})["secret"].(string)
	now := time.Now().Unix() / 30
	e.ok("POST", "/api/me/totp", map[string]string{"password": "langes-passwort", "secret": sec, "code": totpAt(sec, now)})
	login := func(code string) (int, map[string]any) {
		c, m, _ := e.do("", "POST", "/api/login", map[string]string{"name": "marcel", "password": "langes-passwort", "code": code})
		return c, m
	}
	if _, m := login(""); m["needCode"] != true {
		t.Error("Code wird nicht verlangt")
	}
	if c, _ := login(totpAt(sec, now)); c != 401 {
		t.Error("Code ließ sich zweimal benutzen")
	}
	if c, _ := login(totpAt(sec, now+1)); c != 200 {
		t.Error("gültiger Code abgelehnt")
	}
	for i := 0; i < 5; i++ {
		e.do("", "POST", "/api/login", map[string]string{"name": "gast", "password": "falsch"})
	}
	if c, _, _ := e.do("", "POST", "/api/login", map[string]string{"name": "gast", "password": "langes-passwort"}); c != 429 {
		t.Error("keine Sperre nach Fehlversuchen:", c)
	}
	// Löschen beendet die Sitzung sofort.
	e.ok("DELETE", "/api/users/2", nil)
	if c, _, _ := e.do(gast, "GET", "/api/machines", nil); c != 401 {
		t.Error("gelöschter Benutzer ist noch angemeldet:", c)
	}
}

func (e *env) image(kind string) int64 {
	res, err := e.s.db.Exec(`INSERT INTO images(name,kind,status,spec,created) VALUES(?,?,'ready','{"bcd":"boot/bcd","sdi":"boot/boot.sdi","wim":"sources/boot.wim"}',0)`, kind, kind)
	if err != nil {
		e.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestBoot(t *testing.T) {
	e := setup(t)
	e.init()
	e.s.saveSetting("pxe", pxeSettings{Enabled: true})
	if s := e.get("/boot.ipxe?mac=52-54-00-00-00-09&product=NUC"); !strings.Contains(s, "efi && exit 1 ||\nexit 0") || strings.Contains(s, "kernel") {
		t.Fatal("unbekannter Rechner:", s)
	}
	// Ein wartender Rechner erscheint als solcher und bekommt nach der Freigabe sofort den Installer.
	seen := func() string {
		r, _ := http.NewRequest("GET", e.web.URL+"/api/discovered", nil)
		r.Header.Set("Cookie", cookieName+"="+e.ck)
		x, err := e.c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer x.Body.Close()
		b, _ := io.ReadAll(x.Body)
		return string(b)
	}
	if s := seen(); !strings.Contains(s, `"waiting":false`) {
		t.Fatal(s)
	}
	if s := e.get("/boot.ipxe?mac=52-54-00-00-00-09&wait=1"); !strings.Contains(s, "&wait=1") || !strings.Contains(s, "prompt --key 0x1b") {
		t.Fatal(s)
	}
	if s := seen(); !strings.Contains(s, `"waiting":true`) {
		t.Fatal(s)
	}
	wid := e.ok("POST", "/api/machines", map[string]any{"name": "wartend", "console": "none", "mac": "52:54:00:00:00:09"})["id"]
	e.ok("POST", fmt.Sprintf("/api/machines/%v/install", wid), map[string]any{"imageId": e.image("debian"), "confirm": "wartend", "start": true, "params": map[string]any{"hostname": "w1", "username": "marcel", "password": "geheim-123"}})
	if s := e.get("/boot.ipxe?mac=52-54-00-00-00-09&wait=1"); !strings.Contains(s, "kernel http") {
		t.Fatal(s)
	}
	params := map[string]any{"hostname": "pc1", "username": "marcel", "password": `ge"heim<&>1`, "sshKey": ""}
	for _, kind := range []string{"debian", "ubuntu", "windows"} {
		img := e.image(kind)
		mac := map[string]string{"debian": "01", "ubuntu": "02", "windows": "03"}[kind]
		id := e.ok("POST", "/api/machines", map[string]any{"name": "pc-" + kind, "console": "none", "mac": "52:54:00:00:00:" + mac})["id"]
		boot := "/boot.ipxe?mac=52-54-00-00-00-" + mac
		if s := e.get(boot); strings.Contains(s, "kernel") {
			t.Fatal("ohne Auftrag darf nichts installiert werden:", s)
		}
		inst := fmt.Sprintf("/api/machines/%v/install", id)
		if c, _, _ := e.do(e.ck, "POST", inst, map[string]any{"imageId": img, "params": params, "confirm": "anderer"}); c != 400 {
			t.Fatal("Installation ohne Bestätigung:", c)
		}
		e.ok("POST", inst, map[string]any{"imageId": img, "params": params, "confirm": "pc-" + kind})
		s := e.get(boot)
		if !strings.Contains(s, "kernel http://10.0.0.1/") {
			t.Fatal(s)
		}
		var tok string
		e.s.db.QueryRow(`SELECT token FROM jobs WHERE machine_id=?`, id).Scan(&tok)
		file := map[string]string{"debian": "preseed.cfg", "ubuntu": "user-data", "windows": "install.bat"}[kind]
		a := e.get("/boot/" + tok + "/" + file)
		if !strings.HasPrefix(a, "200 ") || !strings.Contains(a, "pc1") {
			t.Fatal(a)
		}
		if kind != "windows" && (strings.Contains(a, "ge\"heim") || !strings.Contains(a, "$6$")) {
			t.Error("Passwort muss gehasht sein:", a)
		}
		if kind == "windows" {
			x := e.get("/boot/" + tok + "/unattend.xml")
			if !strings.Contains(x, "ge&#34;heim&lt;&amp;&gt;1") {
				t.Error("XML nicht maskiert")
			}
		}
		if s := e.get(boot); strings.Contains(s, "kernel") {
			t.Error("Neustart während der Installation beginnt von vorn")
		}
		e.get("/boot/" + tok + "/done")
		if j := e.s.lastJob(int64(id.(float64))); j.Status != "done" || j.params.Hash != "" || j.params.Password != "" {
			t.Errorf("%s: %s %+v", kind, j.Status, j.params)
		}
		if s := e.get("/boot/" + tok + "/" + file); !strings.HasPrefix(s, "404") {
			t.Error("Antwortdatei nach dem Ende noch abrufbar")
		}
	}
	if s := e.get("/files/1/../../pxekvm.db"); strings.HasPrefix(s, "200") {
		t.Error("Ausbruch aus dem Image-Ordner")
	}
	// Eingaben dürfen die Boot-Dateien nicht verändern.
	for _, p := range []Params{{Hostname: "a b"}, {Hostname: "a", Username: "x;reboot"}, {Hostname: "a", Username: "u", Password: "12345678", Disk: "/dev/sda; rm"},
		{Hostname: "a", Username: "u", Password: "12345678", SSHKey: "ssh-ed25519 AAAA x'; reboot"}, {Hostname: "a", Username: "u", Password: "1234567\n8"}} {
		if p.check("debian") == nil {
			t.Errorf("angenommen: %+v", p)
		}
	}
}

func TestDnsmasqConfig(t *testing.T) {
	if _, err := exec.LookPath("dnsmasq"); err != nil {
		t.Skip("dnsmasq fehlt")
	}
	_, n, _ := net.ParseCIDR("10.10.1.0/24")
	c := exec.Command("dnsmasq", "--test", "--conf-file=/dev/stdin")
	c.Stdin = strings.NewReader(dnsmasqConfig("lo", net.IPv4(10, 10, 1, 5), n, "/tmp", "http://10.10.1.5/start.ipxe"))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
}

func TestProxmox(t *testing.T) {
	e := setup(t)
	e.init()
	e.s.saveSetting("pxe", pxeSettings{Enabled: true})
	status, boot := "running", "order=scsi0;ide2"
	var calls []string
	var mu sync.Mutex
	started := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(calls, " "), "status/start")
	}
	order := func() string { mu.Lock(); defer mu.Unlock(); return boot }
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=pxekvm@pve!server=geheim" {
			http.Error(w, "", 401)
			return
		}
		data := func(v any) { json.NewEncoder(w).Encode(map[string]any{"data": v}) }
		p := strings.TrimPrefix(r.URL.Path, "/api2/json")
		if !strings.HasSuffix(p, "/vncwebsocket") {
			mu.Lock()
			defer mu.Unlock()
		}
		if !strings.HasSuffix(p, "/vncwebsocket") {
			calls = append(calls, r.Method+" "+p)
		}
		switch vm := "/nodes/pve01/qemu/101"; {
		case p == "/version":
			data(map[string]string{"version": "9"})
		case p == "/cluster/resources":
			data([]map[string]any{{"vmid": 101, "name": "test", "node": "pve01", "type": "qemu"}, {"vmid": 102, "type": "lxc"}})
		case p == vm+"/config" && r.Method == "PUT":
			r.ParseForm()
			boot = r.Form.Get("boot")
			data(nil)
		case p == vm+"/config":
			data(map[string]any{"net0": "virtio=BC:24:11:00:00:01,bridge=vmbr0", "boot": boot})
		case p == vm+"/status/current":
			data(map[string]string{"status": status})
		case p == vm+"/status/stop":
			status = "stopped"
			data("UPID")
		case p == vm+"/status/start":
			status = "running"
			data("UPID")
		case p == vm+"/vncproxy":
			data(map[string]any{"ticket": "PVEVNC:abc+/=", "port": "5900"})
		case p == vm+"/vncwebsocket":
			if r.URL.Query().Get("vncticket") != "PVEVNC:abc+/=" || r.URL.Query().Get("port") != "5900" {
				t.Error("falsches Ticket", r.URL.RawQuery)
			}
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
			if err != nil {
				return
			}
			c.Write(r.Context(), websocket.MessageBinary, []byte("RFB 003.008\n"))
			_, b, _ := c.Read(r.Context())
			c.Write(r.Context(), websocket.MessageBinary, append([]byte("echo "), b...))
			c.Close(websocket.StatusNormalClosure, "")
		default:
			http.Error(w, "", 404)
		}
	}))
	defer pve.Close()
	fp := e.ok("POST", "/api/settings/proxmox/probe", map[string]string{"url": pve.URL})["fingerprint"].(string)
	set := map[string]string{"url": pve.URL, "tokenId": "pxekvm@pve!server", "secret": "geheim", "fingerprint": strings.Repeat("0", 64)}
	if c, _, _ := e.do(e.ck, "PUT", "/api/settings/proxmox", set); c != 502 {
		t.Fatal("falscher Fingerabdruck angenommen:", c)
	}
	set["fingerprint"] = fp
	e.ok("PUT", "/api/settings/proxmox", set)
	if m := e.ok("GET", "/api/settings/proxmox", nil); m["secret"] != nil || m["hasSecret"] != true {
		t.Error("Geheimnis darf nicht ausgeliefert werden:", m)
	}
	set["url"], set["secret"] = "https://127.0.0.1:1", ""
	if c, _, _ := e.do(e.ck, "PUT", "/api/settings/proxmox", set); c != 400 {
		t.Error("altes Geheimnis darf nicht an eine neue Adresse gehen:", c)
	}
	if m := e.ok("GET", "/api/proxmox/vms/pve01/101/mac", nil); m["mac"] != "bc:24:11:00:00:01" {
		t.Error(m)
	}
	id := e.ok("POST", "/api/machines", map[string]any{"name": "vm1", "console": "proxmox", "node": "pve01", "vmid": 101, "mac": "bc:24:11:00:00:01"})["id"]

	// Konsole
	v := e.ok("POST", fmt.Sprintf("/api/machines/%v/vnc", id), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := "wss" + strings.TrimPrefix(e.web.URL, "https") + "/api/vnc/" + v["id"].(string)
	opt := &websocket.DialOptions{HTTPClient: e.c, HTTPHeader: http.Header{"Cookie": {cookieName + "=" + e.ck}}, Subprotocols: []string{"binary"}}
	ws, _, err := websocket.Dial(ctx, u, opt)
	if err != nil {
		t.Fatal(err)
	}
	if _, b, _ := ws.Read(ctx); string(b) != "RFB 003.008\n" {
		t.Fatal(string(b))
	}
	ws.Write(ctx, websocket.MessageBinary, []byte("hi"))
	if _, b, _ := ws.Read(ctx); string(b) != "echo hi" {
		t.Fatal(string(b))
	}
	ws.CloseNow()
	if _, _, err := websocket.Dial(ctx, u, opt); err == nil {
		t.Error("Konsolen-Ticket ließ sich zweimal benutzen")
	}

	// Installation: Netzwerk nach vorn, voller Neustart, danach zurückstellen
	e.ok("POST", fmt.Sprintf("/api/machines/%v/install", id), map[string]any{"imageId": e.image("debian"), "confirm": "vm1", "start": true,
		"params": map[string]any{"hostname": "vm1", "username": "marcel", "password": "12345678"}})
	for i := 0; i < 50 && !started(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if o := order(); o != "order=net0;scsi0;ide2" {
		t.Error("Boot-Reihenfolge:", o)
	}
	var tok string
	e.s.db.QueryRow(`SELECT token FROM jobs`).Scan(&tok)
	e.get("/boot/" + tok + "/done")
	for i := 0; i < 50 && order() != "order=scsi0;ide2"; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if o := order(); o != "order=scsi0;ide2" {
		t.Error("nicht zurückgestellt:", o)
	}
}

func sshServer(t *testing.T) string {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	sg, _ := ssh.NewSignerFromKey(k)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) == "geheim" {
			return nil, nil
		}
		return nil, fmt.Errorf("nein")
	}}
	cfg.AddHostKey(sg)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rq, _ := nc.Accept()
					go func() {
						for r := range rq {
							r.Reply(true, nil)
						}
					}()
					go func() { ch.Write([]byte("willkommen\r\n")); io.Copy(ch, ch) }()
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestSSH(t *testing.T) {
	e := setup(t)
	e.init()
	id := e.ok("POST", "/api/machines", map[string]any{"name": "pc1", "console": "none"})["id"]
	addr := sshServer(t)
	run := func(pw string) (string, *websocket.Conn) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(e.web.URL, "https")+fmt.Sprintf("/api/machines/%v/ssh", id),
			&websocket.DialOptions{HTTPClient: e.c, HTTPHeader: http.Header{"Cookie": {cookieName + "=" + e.ck}}})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]any{"host": addr, "user": "marcel", "password": pw, "cols": 80, "rows": 24})
		ws.Write(ctx, websocket.MessageText, b)
		_, out, _ := ws.Read(ctx)
		return string(out), ws
	}
	if o, _ := run("falsch"); !strings.Contains(o, "Anmeldung abgelehnt") {
		t.Error(o)
	}
	o, ws := run("geheim")
	if !strings.Contains(o, "willkommen") {
		t.Fatal(o)
	}
	ctx := context.Background()
	ws.Write(ctx, websocket.MessageBinary, []byte("ls"))
	if _, b, _ := ws.Read(ctx); string(b) != "ls" {
		t.Error(string(b))
	}
	ws.CloseNow()
	e.s.db.Exec(`UPDATE hostkeys SET key='ssh-ed25519 anders'`)
	if o, _ := run("geheim"); !strings.Contains(o, "hostkey:"+addr) {
		t.Error("geänderter Hostschlüssel wird nicht gemeldet:", o)
	}
	e.ok("DELETE", "/api/hostkeys/"+url.PathEscape(addr), nil)
	if o, _ := run("geheim"); !strings.Contains(o, "willkommen") {
		t.Error(o)
	}
}

func TestSums(t *testing.T) {
	_, f := sumFor("aa *ubuntu-24.04.3-live-server-amd64.iso\nbb *ubuntu-24.04.4-live-server-amd64.iso\ncc *ubuntu-24.04.4-desktop-amd64.iso\n", mustRe(`^ubuntu-[\d.]+-live-server-amd64\.iso$`))
	if f != "ubuntu-24.04.4-live-server-amd64.iso" {
		t.Error(f)
	}
	if s, _ := sumFor("aa  ./netboot/debian-installer/amd64/linux\n", mustRe(`^netboot/debian-installer/amd64/linux$`)); s != "aa" {
		t.Error(s)
	}
}
func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }

func TestProvision(t *testing.T) {
	e := setup(t)
	var out bytes.Buffer
	if err := e.s.Provision(strings.NewReader("ADMIN_NAME=marcel\nADMIN_PASSWORD=a=b \"c\" $d\\e\nPXE=1\nIMAGES=debian-13\n"), &out); err != nil {
		t.Fatal(err, out.String())
	}
	if c, _, _ := e.do("", "POST", "/api/login", map[string]string{"name": "marcel", "password": `a=b "c" $d\e`}); c != 200 {
		t.Error("Anmeldung nach der Einrichtung:", c)
	}
	if !e.s.pxe.enabled() {
		t.Error("PXE nicht eingeschaltet")
	}
	// Ein zweiter Lauf darf das Konto nicht übernehmen.
	e.s.Provision(strings.NewReader("ADMIN_NAME=fremd\nADMIN_PASSWORD=ganz-anderes-pw\n"), &out)
	if e.s.userCount() != 1 {
		t.Error("zweites Konto angelegt")
	}
	if e.s.Provision(strings.NewReader("PVE_URL=https://127.0.0.1:1\nPVE_TOKEN_ID=a@pve!b\nPVE_SECRET=x\n"), &out) == nil {
		t.Error("unerreichbares Proxmox nicht gemeldet")
	}
}

func TestBootMenu(t *testing.T) {
	e := setup(t)
	e.s.db.Exec(`INSERT INTO images(name,kind,status,size,sha256,spec,created) VALUES('Mint $x || y','live','ready',1,'','{}',0)`)
	m := e.s.bootMenu("pc1 ${foo}, kein Auftrag", "efi-x86_64")
	for _, w := range []string{"choose --default local --timeout", "Mint x // y", ":live1\n", "item --key w warten", "&live=1 ||"} {
		if !strings.Contains(m, w) {
			t.Errorf("%q fehlt:\n%s", w, m)
		}
	}
	for _, l := range regexp.MustCompile(`(?m)^item (?:--key \S+ )?([a-z0-9]+) `).FindAllStringSubmatch(m, -1) { // jeder Eintrag braucht sein Ziel
		if !strings.Contains(m, "\n:"+l[1]+"\n") {
			t.Errorf("Ziel %s fehlt", l[1])
		}
	}
	if strings.Contains(m, "Speichertest") || strings.Contains(e.s.bootMenu("x", "efi-arm64"), "Mint") {
		t.Error("Einträge ohne Datei oder für die falsche Architektur")
	}
}
