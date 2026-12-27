package server

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"text/template"
)

// bootHandler bedient Port 80. Hier gibt es nur Boot-Dateien, alles andere
// leitet auf HTTPS um, denn PXE-Firmware spricht kein HTTPS mit eigenem Zertifikat.
func (s *Server) bootHandler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /boot.ipxe", s.bootScript)
	// Kurze Adresse für den DHCP-Teil, dort sind nur 128 Zeichen erlaubt.
	m.HandleFunc("GET /start.ipxe", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, autoexec, s.bootBase())
	})
	m.HandleFunc("GET /boot/{token}/{file}", s.bootFile)
	m.HandleFunc("POST /boot/{token}/{file}", s.bootFile)
	m.HandleFunc("GET /files/{id}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		img, err := s.image(pathID(r))
		if err != nil || img.Status != "ready" {
			http.NotFound(w, r)
			return
		}
		// http.Dir verhindert Ausbrüche aus dem Image-Ordner.
		r.URL.Path = "/" + r.PathValue("path")
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		http.FileServer(http.Dir(s.imageDir(img.ID))).ServeHTTP(w, r)
	})
	m.HandleFunc("GET /ipxe/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(s.cfg.LibDir, "ipxe", filepath.Base(r.PathValue("file"))))
	})
	m.HandleFunc("GET /tools/{file}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(s.toolDir(), filepath.Base(r.PathValue("file"))))
	})
	m.HandleFunc("GET /boot.png", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, s.cfg.WebFiles, "boot.png")
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.webBase()+"/", http.StatusFound)
	})
	return m
}

// Unter UEFI muss iPXE mit einem Fehler enden: Meldet eine Startoption Erfolg,
// probiert die Firmware die Festplatte nicht mehr, sondern zeigt ihr Menü.
const localBoot = `#!ipxe
echo
echo PXE-KVM: %s
echo Start von der Festplatte ...
sleep 1
iseq ${platform} efi && exit 1 ||
exit 0
`

func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	if len(s) > 80 {
		s = s[:80]
	}
	return strings.ToValidUTF8(s, "")
}

func (s *Server) bootScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	mac, err := normMAC(q.Get("mac"))
	if err != nil || mac == "" {
		fmt.Fprintf(w, localBoot, "keine MAC-Adresse uebermittelt")
		return
	}
	ip := hostOnly(r.RemoteAddr)
	m, err := s.scanMachine(s.db.QueryRow(`SELECT `+machineCols+` FROM machines WHERE mac=?`, mac))
	if err != nil {
		s.db.Exec(`INSERT INTO discovered(mac,ip,vendor,product,platform,seen) VALUES(?,?,?,?,?,?)
			ON CONFLICT(mac) DO UPDATE SET ip=excluded.ip,vendor=excluded.vendor,product=excluded.product,platform=excluded.platform,seen=excluded.seen`,
			mac, ip, clip(q.Get("vendor")), clip(q.Get("product")), clip(q.Get("platform")), now())
		s.db.Exec(`DELETE FROM discovered WHERE mac NOT IN (SELECT mac FROM discovered ORDER BY seen DESC LIMIT 200)`)
		s.events.publish("discovered")
		s.noJob(w, r, nil, mac, "Rechner "+mac+", noch nicht angelegt")
		return
	}
	s.db.Exec(`UPDATE machines SET ip=?,last_seen=? WHERE id=?`, ip, now(), m.ID)
	s.events.publish("machines")
	j := s.activeJob(m.ID)
	if j == nil {
		s.noJob(w, r, m, mac, m.Name+", kein Auftrag")
		return
	}
	if j.Status == "installing" {
		// Der Installer lief schon. Nicht noch einmal von vorn beginnen.
		s.jobEvent(j.ID, "Neustart während der Installation, startet von der Festplatte")
		fmt.Fprintf(w, localBoot, m.Name+", Installation laeuft")
		return
	}
	if j.boots >= 3 {
		s.setJob(j, "failed", "Dreimal per Netzwerk gestartet, ohne dass der Installer sich gemeldet hat")
		fmt.Fprintf(w, localBoot, m.Name+", Auftrag abgebrochen")
		return
	}
	img, err := s.image(j.ImageID)
	if err != nil {
		s.setJob(j, "failed", "Das Image gibt es nicht mehr")
		fmt.Fprintf(w, localBoot, "Image fehlt")
		return
	}
	v := s.vars(m, j, img)
	if img.Kind == "linux" { // eigene Kernel-Parameter dürfen Platzhalter enthalten
		c, err := s.render(img.Spec.Cmdline, v)
		if err != nil {
			s.setJob(j, "failed", "Kernel-Parameter: "+err.Error())
			fmt.Fprintf(w, localBoot, "Fehler in den Kernel-Parametern")
			return
		}
		v.Spec.Cmdline = string(c)
	}
	script, err := s.render(ipxeScripts[img.Kind], v)
	if err != nil {
		slog.Error("Boot-Skript", "err", err)
		s.setJob(j, "failed", "Boot-Skript: "+err.Error())
		fmt.Fprintf(w, localBoot, "Fehler im Boot-Skript")
		return
	}
	s.db.Exec(`UPDATE jobs SET boots=boots+1 WHERE id=?`, j.ID)
	if !s.setJob(j, "booting", "Netzwerk-Boot erkannt ("+ip+"), Installer wird geladen") {
		s.jobEvent(j.ID, "Erneuter Netzwerk-Boot")
	}
	if img.Kind == "live" || img.Kind == "cachyos" && j.params.Env == "live" {
		s.setJob(j, "installing", "Live-System gestartet. Bitte auf der Konsole installieren und danach als fertig markieren")
	}
	if img.Kind == "linux" && img.Spec.Answer == "" {
		s.setJob(j, "installing", "Gestartet. Dieses Image meldet sich nicht zurück, bitte am Ende als fertig markieren")
	}
	if q.Get("wait") != "" { // das Bild des Startmenüs wegräumen, bevor ein Kernel startet
		script = bytes.Replace(script, []byte("#!ipxe\n"), []byte("#!ipxe\nconsole ||\n"), 1)
	}
	w.Write(script)
}

// bootFile liefert Antwortdateien und nimmt die Rückmeldung des Installers an.
func (s *Server) bootFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	j, err := s.scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE token=? AND `+activeJob, r.PathValue("token")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file := r.PathValue("file")
	switch file {
	case "done":
		s.setJob(j, "done", "Installation abgeschlossen")
		io.WriteString(w, "ok\n")
		return
	case "failed":
		reason := failReasons[r.URL.Query().Get("grund")]
		if reason == "" {
			reason = "Der Installer meldet einen Fehler"
		}
		s.setJob(j, "failed", reason)
		io.WriteString(w, "ok\n")
		return
	}
	m, err := s.machine(j.MachineID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	img, err := s.image(j.ImageID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	tpl := answerFiles[img.Kind][file]
	if file == "answer" && img.Kind == "linux" {
		tpl = img.Spec.Answer
	}
	if file == "meta-data" && tpl == "" && img.Kind == "ubuntu" || file == "vendor-data" && img.Kind == "ubuntu" {
		return // leer, aber vorhanden: cloud-init verlangt beide Dateien
	}
	if tpl == "" {
		http.NotFound(w, r)
		return
	}
	b, err := s.render(tpl, s.vars(m, j, img))
	if err != nil {
		slog.Error("Antwortdatei", "file", file, "err", err)
		http.Error(w, "Vorlage fehlerhaft", 500)
		return
	}
	if file == "preseed.cfg" || file == "user-data" || file == "install.bat" || file == "ks.cfg" || file == "cachyos.sh" || file == "answer" {
		s.setJob(j, "installing", "Installer läuft")
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(b)
}

type bootVars struct {
	Server, Files, Boot     string
	Host                    string
	Name                    string
	Lang                    string // Anzeigesprache eines Windows-Images
	WinServer               bool   // Windows Server verlangt ein Kennwort für das eingebaute Administratorkonto
	P                       Params
	Spec                    Spec
	SMBUser, SMBPass, Share string
}

func (s *Server) vars(m *Machine, j *Job, img *Image) bootVars {
	b := s.bootBase()
	lang := img.Spec.Lang
	if lang == "" {
		lang = "de-DE"
	}
	srv := false
	for _, e := range img.Spec.Editions {
		srv = srv || strings.Contains(e.Name, "Server")
	}
	return bootVars{Lang: lang, WinServer: srv, Server: b, Host: s.host(), Files: fmt.Sprintf("%s/files/%d", b, img.ID), Boot: b + "/boot/" + j.token,
		Name: m.Name, P: j.params, Spec: img.Spec, SMBUser: s.cfg.SMBUser, SMBPass: s.cfg.SMBPass,
		Share: fmt.Sprintf(`\\%s\pxekvm\%d\iso`, s.host(), img.ID)}
}

var tplFuncs = template.FuncMap{
	"b64": func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) },
	"xml": func(s string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(s)); return b.String() },
}

func (s *Server) render(t string, v bootVars) ([]byte, error) {
	x, err := template.New("t").Funcs(tplFuncs).Option("missingkey=error").Parse(t)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = x.Execute(&b, v)
	return b.Bytes(), err
}
