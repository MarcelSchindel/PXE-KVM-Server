package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// sshRoutes öffnet ein Terminal im Browser. Zugangsdaten werden nur für die
// Verbindung benutzt und nicht gespeichert.
func (s *Server) sshRoutes(m *http.ServeMux) {
	m.HandleFunc("DELETE /api/hostkeys/{host}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		_, err := s.db.Exec(`DELETE FROM hostkeys WHERE host=?`, r.PathValue("host"))
		s.log(r, "SSH-Hostschlüssel entfernt", r.PathValue("host"))
		return nil, err
	}))
	m.HandleFunc("GET /api/machines/{id}/ssh", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return nil, nil
		}
		defer ws.CloseNow()
		ws.SetReadLimit(1 << 20)
		if err := s.sshSession(r, x, ws); err != nil {
			b, _ := json.Marshal(map[string]string{"error": err.Error()})
			wctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			ws.Write(wctx, websocket.MessageText, b)
		}
		ws.Close(websocket.StatusNormalClosure, "")
		return nil, nil
	}))
}

func (s *Server) sshSession(r *http.Request, x *Machine, ws *websocket.Conn) error {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var in struct {
		Host, User, Password, Key string
		Cols, Rows                int
	}
	hctx, hc := context.WithTimeout(ctx, 15*time.Second)
	_, b, err := ws.Read(hctx)
	hc()
	if err != nil {
		return err
	}
	if json.Unmarshal(b, &in) != nil || in.Host == "" || in.User == "" {
		return errors.New("Adresse und Benutzer fehlen")
	}
	addr := in.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "22")
	}
	var auth []ssh.AuthMethod
	if in.Key != "" {
		var k ssh.Signer
		if in.Password != "" {
			k, err = ssh.ParsePrivateKeyWithPassphrase([]byte(in.Key), []byte(in.Password))
		} else {
			k, err = ssh.ParsePrivateKey([]byte(in.Key))
		}
		if err != nil {
			return errors.New("Der private Schlüssel ist nicht lesbar oder die Passphrase stimmt nicht")
		}
		auth = append(auth, ssh.PublicKeys(k))
	} else {
		auth = append(auth, ssh.Password(in.Password), ssh.KeyboardInteractive(func(_, _ string, q []string, _ []bool) ([]string, error) {
			a := make([]string, len(q))
			for i := range a {
				a[i] = in.Password
			}
			return a, nil
		}))
	}
	keyErr := errors.New("")
	cl, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: in.User, Auth: auth, Timeout: 10 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			got := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
			var known string
			if s.db.QueryRow(`SELECT key FROM hostkeys WHERE host=?`, addr).Scan(&known) != nil {
				_, err := s.db.Exec(`INSERT INTO hostkeys(host,key) VALUES(?,?)`, addr, got)
				return err
			}
			if known != got {
				keyErr = errors.New("hostkey:" + addr)
				return keyErr
			}
			return nil
		}})
	if err != nil {
		if keyErr.Error() != "" {
			return keyErr
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return errors.New("Anmeldung abgelehnt, bitte Benutzer und Passwort prüfen")
		}
		return errors.New("Verbindung fehlgeschlagen: " + err.Error())
	}
	defer cl.Close()
	s.log(r, "Terminal geöffnet: "+in.User+"@"+addr, x.Name)
	se, err := cl.NewSession()
	if err != nil {
		return err
	}
	defer se.Close()
	clamp := func(v, lo, hi int) int { return max(lo, min(hi, v)) }
	if err := se.RequestPty("xterm-256color", clamp(in.Rows, 5, 500), clamp(in.Cols, 20, 1000), ssh.TerminalModes{}); err != nil {
		return err
	}
	stdin, _ := se.StdinPipe()
	out := wsWriter{ctx, ws}
	se.Stdout, se.Stderr = out, out
	if err := se.Shell(); err != nil {
		return err
	}
	go func() {
		defer cl.Close()
		for {
			t, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if t == websocket.MessageBinary {
				stdin.Write(b)
				continue
			}
			var sz struct{ Cols, Rows int }
			if json.Unmarshal(b, &sz) == nil && sz.Cols > 0 {
				se.WindowChange(clamp(sz.Rows, 5, 500), clamp(sz.Cols, 20, 1000))
			}
		}
	}()
	se.Wait()
	return nil
}

type wsWriter struct {
	ctx context.Context
	ws  *websocket.Conn
}

func (w wsWriter) Write(b []byte) (int, error) {
	return len(b), w.ws.Write(w.ctx, websocket.MessageBinary, b)
}
