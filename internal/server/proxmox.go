package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type pveSettings struct {
	URL         string `json:"url"`
	TokenID     string `json:"tokenId"`
	Secret      string `json:"secret,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

func (s *Server) pve() (*pveSettings, error) {
	p := &pveSettings{}
	if !s.setting("proxmox", p) || p.URL == "" {
		return nil, bad("Proxmox ist noch nicht eingerichtet")
	}
	return p, nil
}

func pinnedTLS(fp string) *tls.Config {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	if fp != "" {
		c.InsecureSkipVerify = true
		c.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || certFP(cs.PeerCertificates[0].Raw) != fp {
				return errors.New("das Proxmox-Zertifikat hat sich geändert, bitte die Verbindung neu einrichten")
			}
			return nil
		}
	}
	return c
}

func (p *pveSettings) client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: pinnedTLS(p.Fingerprint), DisableKeepAlives: true}}
}

func (p *pveSettings) auth() string { return "PVEAPIToken=" + p.TokenID + "=" + p.Secret }

func (p *pveSettings) call(ctx context.Context, method, path string, form url.Values, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, p.URL+"/api2/json"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", p.auth())
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := p.client(15 * time.Second).Do(req)
	if err != nil {
		return apiError{502, "Proxmox nicht erreichbar: " + err.Error()}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)))
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			msg += " (Token und Rechte prüfen)"
		}
		return apiError{502, "Proxmox: " + msg}
	}
	if out == nil {
		return nil
	}
	var w struct{ Data json.RawMessage }
	if err := json.Unmarshal(b, &w); err != nil {
		return apiError{502, "Proxmox: Antwort nicht lesbar"}
	}
	return json.Unmarshal(w.Data, out)
}

func vmPath(m *Machine) string { return fmt.Sprintf("/nodes/%s/qemu/%d", m.Node, m.VMID) }

func (s *Server) pvePower(ctx context.Context, m *Machine, action string) error {
	p, err := s.pve()
	if err != nil {
		return err
	}
	a := map[string]string{"on": "start", "press": "shutdown", "off": "stop", "reset": "reset"}[action]
	if action == "on" || action == "press" {
		var st struct{ Status string }
		if err := p.call(ctx, "GET", vmPath(m)+"/status/current", nil, &st); err != nil {
			return err
		}
		if st.Status == "running" && action == "on" {
			return nil
		}
		if st.Status != "running" {
			a = "start"
		}
	}
	return p.call(ctx, "POST", vmPath(m)+"/status/"+a, url.Values{}, nil)
}

var reNet = regexp.MustCompile(`^net\d+$`)

// pveNetboot stellt die VM vorübergehend auf Netzwerk-Boot und startet sie neu.
func (s *Server) pveNetboot(ctx context.Context, m *Machine, job int64) error {
	p, err := s.pve()
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := p.call(ctx, "GET", vmPath(m)+"/config", nil, &cfg); err != nil {
		return err
	}
	nic := ""
	for k, v := range cfg {
		if reNet.MatchString(k) && strings.Contains(strings.ToLower(fmt.Sprint(v)), m.MAC) {
			nic = k
		}
	}
	if nic == "" {
		return errors.New("keine Netzwerkkarte der VM hat die hinterlegte MAC-Adresse")
	}
	old, _ := cfg["boot"].(string)
	var order []string
	for _, d := range strings.Split(strings.TrimPrefix(old, "order="), ";") {
		if d != "" && d != nic && !strings.Contains(d, "=") {
			order = append(order, d)
		}
	}
	want := "order=" + strings.Join(append([]string{nic}, order...), ";")
	if want != old {
		if old != "" {
			s.db.Exec(`UPDATE jobs SET params=json_set(params,'$.oldBoot',?) WHERE id=?`, old, job)
		}
		if err := p.call(ctx, "PUT", vmPath(m)+"/config", url.Values{"boot": {want}}, nil); err != nil {
			return err
		}
	}
	// Eine geänderte Boot-Reihenfolge gilt erst nach vollem Stopp.
	var st struct{ Status string }
	if err := p.call(ctx, "GET", vmPath(m)+"/status/current", nil, &st); err != nil {
		return err
	}
	if st.Status == "running" {
		if err := p.call(ctx, "POST", vmPath(m)+"/status/stop", url.Values{}, nil); err != nil {
			return err
		}
		for i := 0; i < 60 && st.Status == "running"; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			if err := p.call(ctx, "GET", vmPath(m)+"/status/current", nil, &st); err != nil {
				return err
			}
		}
	}
	return p.call(ctx, "POST", vmPath(m)+"/status/start", url.Values{}, nil)
}

func (s *Server) pveRestoreBoot(j *Job) {
	m, err := s.machine(j.MachineID)
	if err != nil || m.Console != "proxmox" {
		return
	}
	p, err := s.pve()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.call(ctx, "PUT", vmPath(m)+"/config", url.Values{"boot": {j.params.OldBoot}}, nil); err != nil {
		s.jobEvent(j.ID, "Boot-Reihenfolge ließ sich nicht zurückstellen: "+err.Error())
		return
	}
	s.jobEvent(j.ID, "Boot-Reihenfolge der VM zurückgestellt")
}

type vncTicket struct {
	node, port, ticket string
	vmid               int
	expires            time.Time
}

func (s *Server) proxmoxRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/settings/proxmox", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		p := pveSettings{}
		s.setting("proxmox", &p)
		has := p.Secret != ""
		return map[string]any{"url": p.URL, "tokenId": p.TokenID, "fingerprint": p.Fingerprint, "hasSecret": has}, nil
	}))
	m.HandleFunc("POST /api/settings/proxmox/probe", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ URL string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		u, err := url.Parse(strings.TrimRight(strings.TrimSpace(in.URL), "/"))
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, bad("Adresse bitte so angeben: https://10.10.1.10:8006")
		}
		h := u.Host
		if u.Port() == "" {
			h += ":443"
		}
		d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} // nur, um den Fingerabdruck zu zeigen
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		c, err := d.DialContext(ctx, "tcp", h)
		if err != nil {
			return nil, apiError{502, "Proxmox nicht erreichbar: " + err.Error()}
		}
		defer c.Close()
		return map[string]string{"fingerprint": certFP(c.(*tls.Conn).ConnectionState().PeerCertificates[0].Raw)}, nil
	}))
	m.HandleFunc("PUT /api/settings/proxmox", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in pveSettings
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
		if in.URL == "" {
			s.db.Exec(`DELETE FROM settings WHERE key='proxmox'`)
			s.log(r, "Proxmox-Verbindung entfernt", "")
			return nil, nil
		}
		u, err := url.Parse(in.URL)
		if err != nil || u.Scheme != "https" || u.Path != "" {
			return nil, bad("Adresse bitte so angeben: https://10.10.1.10:8006")
		}
		old := pveSettings{}
		s.setting("proxmox", &old)
		if in.Secret == "" {
			if old.URL != in.URL || old.TokenID != in.TokenID {
				return nil, bad("Bei geänderter Adresse oder Token-ID bitte auch das Token-Geheimnis eingeben")
			}
			in.Secret = old.Secret
		}
		if !strings.Contains(in.TokenID, "!") || strings.ContainsAny(in.TokenID+in.Secret, "\r\n ") {
			return nil, bad("Die Token-ID sieht so aus: pxekvm@pve!server")
		}
		if err := in.call(r.Context(), "GET", "/version", nil, nil); err != nil {
			return nil, err
		}
		s.log(r, "Proxmox-Verbindung gespeichert", in.URL)
		return nil, s.saveSetting("proxmox", in)
	}))
	m.HandleFunc("GET /api/proxmox/vms", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := s.pve()
		if err != nil {
			return nil, err
		}
		type vm struct {
			VMID     int    `json:"vmid"`
			Name     string `json:"name"`
			Node     string `json:"node"`
			Status   string `json:"status"`
			Type     string `json:"type"`
			Template int    `json:"template"`
		}
		var all []vm
		if err := p.call(r.Context(), "GET", "/cluster/resources?type=vm", nil, &all); err != nil {
			return nil, err
		}
		out := []vm{}
		for _, v := range all {
			if v.Type == "qemu" && v.Template == 0 {
				out = append(out, v)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].VMID < out[j].VMID })
		return out, nil
	}))
	reMAC := regexp.MustCompile(`(?i)([0-9a-f]{2}:){5}[0-9a-f]{2}`)
	m.HandleFunc("GET /api/proxmox/vms/{node}/{vmid}/mac", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := s.pve()
		if err != nil {
			return nil, err
		}
		var cfg map[string]any
		if err := p.call(r.Context(), "GET", "/nodes/"+url.PathEscape(r.PathValue("node"))+"/qemu/"+url.PathEscape(r.PathValue("vmid"))+"/config", nil, &cfg); err != nil {
			return nil, err
		}
		return map[string]string{"mac": strings.ToLower(reMAC.FindString(fmt.Sprint(cfg["net0"])))}, nil
	}))
	// Nur Admins: Eine VNC-Sitzung lässt sich auf dem Server nicht auf reines Zusehen beschränken.
	m.HandleFunc("POST /api/machines/{id}/vnc", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		if x.Console != "proxmox" {
			return nil, bad("Dieser Rechner ist keine Proxmox-VM")
		}
		p, err := s.pve()
		if err != nil {
			return nil, err
		}
		var t struct {
			Ticket string
			Port   json.RawMessage
		}
		if err := p.call(r.Context(), "POST", vmPath(x)+"/vncproxy", url.Values{"websocket": {"1"}}, &t); err != nil {
			return nil, err
		}
		id := randHex(16)
		s.vnc.Store(id, vncTicket{x.Node, strings.Trim(string(t.Port), `"`), t.Ticket, x.VMID, time.Now().Add(20 * time.Second)})
		time.AfterFunc(30*time.Second, func() { s.vnc.Delete(id) })
		s.log(r, "Konsole geöffnet", x.Name)
		return map[string]string{"id": id, "password": t.Ticket}, nil
	}))
	m.HandleFunc("GET /api/vnc/{ticket}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		v, ok := s.vnc.LoadAndDelete(r.PathValue("ticket"))
		if !ok || time.Now().After(v.(vncTicket).expires) {
			return nil, apiError{404, "Konsole abgelaufen"}
		}
		t := v.(vncTicket)
		p, err := s.pve()
		if err != nil {
			return nil, err
		}
		target := "wss" + strings.TrimPrefix(p.URL, "https") + fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/vncwebsocket?port=%s&vncticket=%s",
			t.node, t.vmid, url.QueryEscape(t.port), url.QueryEscape(t.ticket))
		dctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		up, _, err := websocket.Dial(dctx, target, &websocket.DialOptions{HTTPClient: p.client(0),
			HTTPHeader: http.Header{"Authorization": {p.auth()}}, Subprotocols: []string{"binary"}})
		cancel()
		if err != nil {
			return nil, apiError{502, "Proxmox-Konsole: " + err.Error()}
		}
		defer up.CloseNow()
		down, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return nil, nil
		}
		defer down.CloseNow()
		up.SetReadLimit(-1)
		down.SetReadLimit(1 << 20)
		ctx, stop := context.WithCancel(r.Context())
		defer stop()
		pipe := func(dst, src *websocket.Conn) {
			defer stop()
			for {
				typ, b, err := src.Read(ctx)
				if err != nil || dst.Write(ctx, typ, b) != nil {
					return
				}
			}
		}
		go pipe(up, down)
		pipe(down, up)
		return nil, nil
	}))
}
