package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/agent"
	"github.com/MarcelSchindel/PXE-KVM-Server/internal/proto"
	"github.com/coder/websocket"
)

// hub hält die Verbindungen aller KVM-Boxen.
type hub struct {
	s     *Server
	mu    sync.Mutex
	conns map[int64]*agentConn
}

type agentConn struct {
	ws      *websocket.Conn
	mu      sync.Mutex
	status  *proto.Status
	pending map[string]chan proto.Msg
	done    chan struct{}
}

func (h *hub) get(id int64) *agentConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[id]
}

func (h *hub) status(id int64) *proto.Status {
	c := h.get(id)
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (h *hub) drop(id int64) {
	if c := h.get(id); c != nil {
		c.ws.CloseNow()
	}
}

func (h *hub) disconnectBrowsers() {
	h.mu.Lock()
	ids := make([]int64, 0, len(h.conns))
	for id := range h.conns {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		go h.call(context.Background(), id, proto.TypeDisconnect, nil, nil)
	}
}

// call schickt eine Anfrage an die Box und wartet auf die Antwort.
func (h *hub) call(ctx context.Context, id int64, typ string, in, out any) error {
	c := h.get(id)
	if c == nil {
		return apiError{503, "Die KVM-Box ist nicht verbunden"}
	}
	m := proto.Msg{ID: randHex(8), Type: typ}
	m.Data, _ = json.Marshal(in)
	b, _ := json.Marshal(m)
	ch := make(chan proto.Msg, 1)
	c.mu.Lock()
	c.pending[m.ID] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, m.ID); c.mu.Unlock() }()
	// Nicht den Anfragekontext zum Schreiben nutzen, ein Abbruch würde die Box trennen.
	wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := c.ws.Write(wctx, websocket.MessageText, b)
	cancel()
	if err != nil {
		return apiError{503, "Die KVM-Box antwortet nicht"}
	}
	select {
	case r := <-ch:
		if r.Error != "" {
			return apiError{502, "KVM-Box: " + r.Error}
		}
		if out != nil {
			return json.Unmarshal(r.Data, out)
		}
		return nil
	case <-c.done:
		return apiError{503, "Die Verbindung zur KVM-Box ist abgebrochen"}
	case <-ctx.Done():
		return apiError{504, "Die KVM-Box antwortet nicht"}
	}
}

func (s *Server) agentMachine(r *http.Request) (int64, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(tok) < 32 {
		return 0, false
	}
	var id int64
	err := s.db.QueryRow(`SELECT id FROM machines WHERE console='agent' AND agent_hash=?`, sha256Hex(tok)).Scan(&id)
	return id, err == nil
}

func (s *Server) agentRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /agent/ws", func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.agentMachine(r)
		if !ok {
			http.Error(w, "Zugang abgelehnt", 401)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(1 << 20)
		s.agents.serve(r.Context(), id, ws)
	})
	m.HandleFunc("GET /agent/images/{id}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.agentMachine(r); !ok {
			http.Error(w, "Zugang abgelehnt", 401)
			return
		}
		img, err := s.image(pathID(r))
		if err != nil || img.Spec.Disk == "" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.imageDir(img.ID), img.Spec.Disk))
	})
	m.HandleFunc("GET /agent/install.sh", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(s.cfg.LibDir, "agent", "install-agent.sh"))
	})
	m.HandleFunc("GET /agent/bin/{arch}", func(w http.ResponseWriter, r *http.Request) {
		a := r.PathValue("arch")
		if a != "amd64" && a != "arm64" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.cfg.LibDir, "agent", "pxekvm-agent-"+a))
	})
}

func (h *hub) serve(ctx context.Context, id int64, ws *websocket.Conn) {
	c := &agentConn{ws: ws, pending: map[string]chan proto.Msg{}, done: make(chan struct{})}
	h.mu.Lock()
	if old := h.conns[id]; old != nil {
		old.ws.CloseNow()
	}
	h.conns[id] = c
	h.mu.Unlock()
	h.s.events.publish("machines")
	defer func() {
		close(c.done)
		ws.CloseNow()
		h.mu.Lock()
		if h.conns[id] == c {
			delete(h.conns, id)
		}
		h.mu.Unlock()
		h.s.events.publish("machines")
	}()
	for {
		rctx, cancel := context.WithTimeout(ctx, 40*time.Second) // Box meldet sich spätestens alle 15 s
		_, b, err := ws.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		var m proto.Msg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		switch m.Type {
		case proto.TypeStatus:
			st := &proto.Status{}
			if json.Unmarshal(m.Data, st) == nil {
				c.mu.Lock()
				changed := c.status == nil || *c.status != *st
				c.status = st
				c.mu.Unlock()
				if changed {
					h.s.events.publish("machines")
				}
			}
		case proto.TypeReply:
			c.mu.Lock()
			ch := c.pending[m.ID]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- m:
				default:
				}
			}
		}
	}
}

func (s *Server) enrollCommand(token string) string {
	pin, fp := "", ""
	if p := s.certs.pubkeyPin(); p != "" {
		pin = " -k --pinnedpubkey '" + p + "'"
		fp = " --fingerprint " + s.certs.fingerprint()
	}
	return fmt.Sprintf("curl -fsSL%s %s/agent/install.sh -o install-agent.sh && sudo bash install-agent.sh --server %s --token %s%s",
		pin, s.webBase(), s.webBase(), token, fp)
}

// startDemo betreibt den simulierten Rechner als KVM-Box im eigenen Prozess.
func (s *Server) startDemo() {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if s.demoStop != nil {
		s.demoStop()
		s.demoStop = nil
	}
	var id int64
	if s.db.QueryRow(`SELECT id FROM machines WHERE demo=1`).Scan(&id) != nil {
		return
	}
	tok := randHex(32)
	s.db.Exec(`UPDATE machines SET agent_hash=? WHERE id=?`, sha256Hex(tok), id)
	ctx, cancel := context.WithCancel(s.ctx)
	port := "443"
	if i := strings.LastIndex(s.cfg.HTTPS, ":"); i >= 0 {
		port = s.cfg.HTTPS[i+1:]
	}
	p, err := s.certs.get(nil)
	if err != nil {
		cancel()
		return
	}
	cfg := &agent.Config{Server: "https://127.0.0.1:" + port, Token: tok, Fingerprint: certFP(p.Certificate[0]),
		Source: "sim", Encoder: "x264", Bitrate: 8000, UDPPort: s.cfg.DemoUDP, DataDir: filepath.Join(s.cfg.DataDir, "demo")}
	cfg.GPIO.LED = -1
	a, err := agent.New(cfg, s.cfg.Version)
	if err != nil {
		cancel()
		s.audit("System", "", "Demo-Rechner startet nicht", err.Error())
		return
	}
	s.demoStop = func() { cancel(); a.Close() }
	go a.Run(ctx)
}

func (s *Server) stopDemo() {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if s.demoStop != nil {
		s.demoStop()
		s.demoStop = nil
	}
	os.RemoveAll(filepath.Join(s.cfg.DataDir, "demo"))
}

var errNoBox = errors.New("Dieser Rechner hat keine KVM-Box")
