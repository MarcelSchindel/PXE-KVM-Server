// Package server ist die zentrale Anwendung: Weboberfläche, Rechner, Images und PXE.
package server

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	DataDir  string `json:"dataDir"`
	LibDir   string `json:"libDir"` // mitgelieferte Boot-Dateien und Agent-Programme
	HTTPS    string `json:"https"`
	HTTP     string `json:"http"`
	TLSCert  string `json:"tlsCert"`
	TLSKey   string `json:"tlsKey"`
	Host     string `json:"host"` // Adresse, unter der Rechner den Server erreichen; leer = automatisch
	DemoUDP  int    `json:"demoUdpPort"`
	SMBUser  string `json:"smbUser"`
	SMBPass  string `json:"smbPassword"`
	Version  string `json:"-"`
	WebFiles fs.FS  `json:"-"`
}

func LoadConfig(path string) (*Config, error) {
	c := &Config{DataDir: "/var/lib/pxekvm", LibDir: "/usr/local/lib/pxekvm", HTTPS: ":443", HTTP: ":80", DemoUDP: 8190}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	return c, json.Unmarshal(b, c)
}

type Server struct {
	cfg       *Config
	db        *sql.DB
	certs     *certStore
	lim       limiter
	dummyHash string
	agents    *hub
	events    *events
	pxe       *pxe
	waiting   sync.Map // MAC → Zeitpunkt der letzten Nachfrage eines wartenden Rechners
	vnc       sync.Map // einmalige Tickets für Proxmox-Konsolen
	ctx       context.Context
	demoStop  context.CancelFunc
	demoMu    sync.Mutex
}

func New(cfg *Config) (*Server, error) {
	for _, d := range []string{"", "images", "tftp"} {
		if err := os.MkdirAll(filepath.Join(cfg.DataDir, d), 0o750); err != nil {
			return nil, err
		}
	}
	db, err := openDB(filepath.Join(cfg.DataDir, "pxekvm.db"))
	if err != nil {
		return nil, fmt.Errorf("Datenbank: %w", err)
	}
	os.Chmod(filepath.Join(cfg.DataDir, "pxekvm.db"), 0o600)
	s := &Server{cfg: cfg, db: db, dummyHash: hashPassword(randHex(8)), events: newEvents(), ctx: context.Background()}
	s.agents = &hub{s: s, conns: map[int64]*agentConn{}}
	s.pxe = &pxe{s: s}
	if s.certs, err = newCertStore(cfg); err != nil {
		return nil, fmt.Errorf("Zertifikat: %w", err)
	}
	return s, nil
}

func (s *Server) Run(ctx context.Context) error {
	s.ctx = ctx
	// Abgebrochene Downloads vom letzten Lauf kennzeichnen.
	s.db.Exec(`UPDATE images SET status='error', error='Durch einen Neustart abgebrochen' WHERE status IN ('loading','preparing')`)
	if code := s.prepareSetup(); code != "" {
		slog.Info("Einrichtung offen", "adresse", "https://"+s.host()+"/", "code", code)
	}
	hs := &http.Server{Addr: s.cfg.HTTPS, Handler: s.webHandler(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: s.certs.get, NextProtos: []string{"http/1.1"}},
		ErrorLog:  slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug)}
	bs := &http.Server{Addr: s.cfg.HTTP, Handler: s.bootHandler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- hs.ListenAndServeTLS("", "") }()
	go func() { errc <- bs.ListenAndServe() }()
	go s.pxe.run(ctx)
	go s.watchJobs(ctx)
	s.preload()
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.startDemo()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sc, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hs.Shutdown(sc)
	bs.Shutdown(sc)
	hs.Close()
	return s.db.Close()
}

// host ist die Adresse für Boot-Skripte und die Einrichtung der KVM-Boxen.
func (s *Server) host() string {
	if s.cfg.Host != "" {
		return s.cfg.Host
	}
	// Läuft PXE auf einer eigenen Schnittstelle, müssen die Rechner genau diese Adresse erreichen.
	if set := s.pxe.settings(); set.Iface != "" {
		if ip, _, _ := ifaceAddr(set.Iface); ip != nil {
			return ip.String()
		}
	}
	if ip, _, _ := primaryIface(); ip != nil {
		return ip.String()
	}
	return "127.0.0.1"
}

func (s *Server) bootBase() string {
	_, port, _ := net.SplitHostPort(s.cfg.HTTP)
	if port == "" || port == "80" {
		return "http://" + s.host()
	}
	return "http://" + s.host() + ":" + port
}

func (s *Server) webBase() string {
	_, port, _ := net.SplitHostPort(s.cfg.HTTPS)
	if port == "" || port == "443" {
		return "https://" + s.host()
	}
	return "https://" + s.host() + ":" + port
}

func primaryIface() (net.IP, *net.IPNet, string) {
	b, _ := os.ReadFile("/proc/net/route")
	name := ""
	for _, l := range strings.Split(string(b), "\n")[1:] {
		if f := strings.Fields(l); len(f) > 2 && f[1] == "00000000" {
			name = f[0]
			break
		}
	}
	return ifaceAddr(name)
}

func ifaceAddr(name string) (net.IP, *net.IPNet, string) {
	if i, err := net.InterfaceByName(name); err == nil {
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return n.IP.To4(), &net.IPNet{IP: n.IP.Mask(n.Mask).To4(), Mask: n.Mask}, name
			}
		}
	}
	return nil, nil, name
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func (s *Server) webHandler() http.Handler {
	m := http.NewServeMux()
	s.authRoutes(m)
	s.machineRoutes(m)
	s.jobRoutes(m)
	s.imageRoutes(m)
	s.proxmoxRoutes(m)
	s.sshRoutes(m)
	s.agentRoutes(m)
	s.settingsRoutes(m)
	m.HandleFunc("GET /api/events", s.user(s.events.serve))
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]string{"error": "nicht gefunden"})
	})
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
	files := http.FileServerFS(s.cfg.WebFiles)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if st, err := fs.Stat(s.cfg.WebFiles, p); p == "" || err != nil || st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			r.URL.Path = "/"
		} else if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; media-src 'self' blob:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		m.ServeHTTP(w, r)
	})
}

// events informiert offene Browser per Server-Sent Events, welche Daten neu sind.
type events struct {
	mu   sync.Mutex
	subs map[chan string]bool
}

func newEvents() *events { return &events{subs: map[chan string]bool{}} }

func (e *events) publish(topic string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for c := range e.subs {
		select {
		case c <- topic:
		default:
		}
	}
}

func (e *events) serve(w http.ResponseWriter, r *http.Request) (any, error) {
	c := make(chan string, 32)
	e.mu.Lock()
	e.subs[c] = true
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.subs, c); e.mu.Unlock() }()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	fmt.Fprint(w, "data: hello\n\n")
	rc.Flush()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil, nil
		case topic := <-c:
			fmt.Fprintf(w, "data: %s\n\n", topic)
		case <-t.C:
			fmt.Fprint(w, ": ping\n\n")
		}
		if rc.Flush() != nil {
			return nil, nil
		}
	}
}
