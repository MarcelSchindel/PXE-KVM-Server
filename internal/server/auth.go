package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type User struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"` // admin oder viewer
	TOTP bool   `json:"totp"`
}

type ctxKey struct{}

func userOf(r *http.Request) *User {
	u, _ := r.Context().Value(ctxKey{}).(*User)
	return u
}

const (
	cookieName  = "__Host-pxekvm"
	sessionTime = 14 * 24 * time.Hour
)

// apiError wird mit seinem Status an den Browser geschickt, alles andere als 500.
type apiError struct {
	code int
	msg  string
}

func (e apiError) Error() string { return e.msg }
func bad(msg string) error       { return apiError{400, msg} }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := d.Decode(v); err != nil {
		return bad("Anfrage nicht lesbar")
	}
	return nil
}

type handler func(w http.ResponseWriter, r *http.Request) (any, error)

func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := h(w, r)
		if err != nil {
			var ae apiError
			code := 500
			if errors.As(err, &ae) {
				code = ae.code
			} else if notFound(err) {
				code, err = 404, errors.New("nicht gefunden")
			} else if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				code, err = 409, errors.New("Name oder MAC-Adresse ist schon vergeben")
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		if v != nil {
			writeJSON(w, 200, v)
		} else if r.Header.Get("Upgrade") == "" {
			w.WriteHeader(204)
		}
	}
}

// sameOrigin blockt Anfragen fremder Webseiten.
func sameOrigin(r *http.Request) bool {
	if f := r.Header.Get("Sec-Fetch-Site"); f != "" && f != "same-origin" && f != "none" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (s *Server) session(r *http.Request) *User {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil
	}
	u := &User{}
	var totp string
	err = s.db.QueryRow(`SELECT u.id,u.name,u.role,u.totp FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.hash=? AND s.expires>?`,
		sha256Hex(c.Value), now()).Scan(&u.ID, &u.Name, &u.Role, &totp)
	if err != nil {
		return nil
	}
	u.TOTP = totp != ""
	return u
}

// user verlangt eine Anmeldung, admin zusätzlich die Admin-Rolle.
func (s *Server) user(h handler) http.HandlerFunc  { return s.guard(h, false) }
func (s *Server) admin(h handler) http.HandlerFunc { return s.guard(h, true) }

func (s *Server) guard(h handler, admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != "GET" || r.Header.Get("Upgrade") != "") && !sameOrigin(r) {
			writeJSON(w, 403, map[string]string{"error": "Anfrage von fremder Seite abgelehnt"})
			return
		}
		u := s.session(r)
		if u == nil {
			writeJSON(w, 401, map[string]string{"error": "Bitte anmelden"})
			return
		}
		if admin && u.Role != "admin" {
			writeJSON(w, 403, map[string]string{"error": "Dafür sind Adminrechte nötig"})
			return
		}
		s.wrap(h)(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}

func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (s *Server) log(r *http.Request, action, target string) {
	name := "-"
	if u := userOf(r); u != nil {
		name = u.Name
	}
	s.audit(name, clientIP(r), action, target)
}

// limiter bremst das Raten von Passwörtern: 5 Fehlversuche, dann 1 Minute Pause.
type limiter struct {
	mu sync.Mutex
	m  map[string]*attempts
}
type attempts struct {
	n     int
	until time.Time
}

func (l *limiter) ok(keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if a := l.m[k]; a != nil && a.n >= 5 && time.Now().Before(a.until) {
			return false
		}
	}
	return true
}

func (l *limiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil || len(l.m) > 5000 {
		l.m = map[string]*attempts{}
	}
	for _, k := range keys {
		a := l.m[k]
		if a == nil || time.Now().After(a.until) {
			a = &attempts{}
			l.m[k] = a
		}
		a.n++
		a.until = time.Now().Add(time.Minute)
	}
}

func (s *Server) userCount() (n int) {
	s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return
}

func (s *Server) setupCodeFile() string { return filepath.Join(s.cfg.DataDir, "setup-code") }

func (s *Server) prepareSetup() string {
	if s.userCount() > 0 {
		os.Remove(s.setupCodeFile())
		return ""
	}
	if b, err := os.ReadFile(s.setupCodeFile()); err == nil && len(b) > 8 {
		return strings.TrimSpace(string(b))
	}
	c := randHex(6)
	os.WriteFile(s.setupCodeFile(), []byte(c+"\n"), 0o600)
	return c
}

var reUser = regexp.MustCompile(`^[\p{L}\p{N}._-]{2,40}$`)

func checkNewUser(name, pw string) error {
	if !reUser.MatchString(name) {
		return bad("Benutzername: 2 bis 40 Zeichen, Buchstaben, Ziffern, Punkt, Strich")
	}
	return checkNewPassword(pw)
}

func checkNewPassword(pw string) error {
	if len([]rune(pw)) < 10 || len(pw) > 200 {
		return bad("Das Passwort braucht mindestens 10 Zeichen")
	}
	return nil
}

func (s *Server) startSession(w http.ResponseWriter, id int64) error {
	tok := randHex(32)
	s.db.Exec(`DELETE FROM sessions WHERE expires<?`, now())
	if _, err := s.db.Exec(`INSERT INTO sessions(hash,user_id,expires) VALUES(?,?,?)`, sha256Hex(tok), id, time.Now().Add(sessionTime).Unix()); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTime.Seconds())})
	return nil
}

func (s *Server) authRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/state", s.wrap(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]any{"setup": s.userCount() == 0, "user": s.session(r), "version": s.cfg.Version}, nil
	}))
	m.HandleFunc("POST /api/setup", s.wrap(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Code, Name, Password string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if !sameOrigin(r) || s.userCount() > 0 {
			return nil, apiError{403, "Die Einrichtung ist schon abgeschlossen"}
		}
		if !s.lim.ok("setup") {
			return nil, apiError{429, "Zu viele Versuche, bitte eine Minute warten"}
		}
		if code := s.prepareSetup(); code == "" || strings.TrimSpace(in.Code) != code {
			s.lim.fail("setup")
			return nil, apiError{403, "Der Einrichtungscode stimmt nicht"}
		}
		if err := checkNewUser(in.Name, in.Password); err != nil {
			return nil, err
		}
		res, err := s.db.Exec(`INSERT INTO users(name,pass,role,created) SELECT ?,?,'admin',? WHERE NOT EXISTS(SELECT 1 FROM users)`, in.Name, hashPassword(in.Password), now())
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, apiError{403, "Die Einrichtung ist schon abgeschlossen"}
		}
		id, _ := res.LastInsertId()
		os.Remove(s.setupCodeFile())
		s.audit(in.Name, clientIP(r), "Einrichtung abgeschlossen", "")
		return nil, s.startSession(w, id)
	}))
	m.HandleFunc("POST /api/login", s.wrap(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Name, Password, Code string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if !sameOrigin(r) {
			return nil, apiError{403, "Anfrage von fremder Seite abgelehnt"}
		}
		keys := []string{"ip:" + clientIP(r), "u:" + strings.ToLower(in.Name)}
		if !s.lim.ok(keys...) {
			return nil, apiError{429, "Zu viele Versuche, bitte eine Minute warten"}
		}
		var id, last int64
		var pass, totp string
		err := s.db.QueryRow(`SELECT id,pass,totp,totp_last FROM users WHERE name=?`, in.Name).Scan(&id, &pass, &totp, &last)
		if err != nil {
			pass = s.dummyHash // gleiche Rechenzeit, auch wenn es den Benutzer nicht gibt
		}
		if !checkPassword(pass, in.Password) || err != nil {
			s.lim.fail(keys...)
			s.audit(in.Name, clientIP(r), "Anmeldung fehlgeschlagen", "")
			return nil, apiError{401, "Benutzername oder Passwort stimmt nicht"}
		}
		if totp != "" {
			if in.Code == "" {
				return map[string]bool{"needCode": true}, nil
			}
			c, ok := checkTOTP(totp, in.Code, last)
			if !ok {
				s.lim.fail(keys...)
				return nil, apiError{401, "Der Code stimmt nicht oder wurde schon benutzt"}
			}
			s.db.Exec(`UPDATE users SET totp_last=? WHERE id=?`, c, id)
		}
		s.audit(in.Name, clientIP(r), "Angemeldet", "")
		return map[string]bool{"ok": true}, s.startSession(w, id)
	}))
	m.HandleFunc("POST /api/logout", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if c, err := r.Cookie(cookieName); err == nil {
			s.db.Exec(`DELETE FROM sessions WHERE hash=?`, sha256Hex(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
		return nil, nil
	}))
	verify := func(r *http.Request, pw string) error {
		var h string
		u := userOf(r)
		key := "pw:" + u.Name
		if !s.lim.ok(key) {
			return apiError{429, "Zu viele Versuche, bitte eine Minute warten"}
		}
		if err := s.db.QueryRow(`SELECT pass FROM users WHERE id=?`, u.ID).Scan(&h); err != nil {
			return err
		}
		if !checkPassword(h, pw) {
			s.lim.fail(key)
			return apiError{403, "Das aktuelle Passwort stimmt nicht"}
		}
		return nil
	}
	m.HandleFunc("POST /api/me/password", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Current, New string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if err := verify(r, in.Current); err != nil {
			return nil, err
		}
		if err := checkNewPassword(in.New); err != nil {
			return nil, err
		}
		id := userOf(r).ID
		s.db.Exec(`UPDATE users SET pass=? WHERE id=?`, hashPassword(in.New), id)
		s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
		s.log(r, "Passwort geändert", "")
		s.agents.disconnectBrowsers()
		return nil, s.startSession(w, id)
	}))
	m.HandleFunc("POST /api/me/totp", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Password, Secret, Code string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		u := userOf(r)
		if in.Secret == "" { // Schritt 1: neues Geheimnis vorschlagen
			sec := newTOTPSecret()
			return map[string]string{"secret": sec, "uri": "otpauth://totp/PXE-KVM:" + url.PathEscape(u.Name) + "?secret=" + sec + "&issuer=PXE-KVM"}, nil
		}
		if err := verify(r, in.Password); err != nil {
			return nil, err
		}
		c, ok := checkTOTP(in.Secret, in.Code, 0)
		if !ok || len(in.Secret) != 32 {
			return nil, bad("Der Code stimmt nicht")
		}
		_, err := s.db.Exec(`UPDATE users SET totp=?,totp_last=? WHERE id=?`, in.Secret, c, u.ID)
		s.log(r, "Zwei-Faktor-Anmeldung eingeschaltet", "")
		return nil, err
	}))
	m.HandleFunc("DELETE /api/me/totp", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Password string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if err := verify(r, in.Password); err != nil {
			return nil, err
		}
		_, err := s.db.Exec(`UPDATE users SET totp='' WHERE id=?`, userOf(r).ID)
		s.log(r, "Zwei-Faktor-Anmeldung ausgeschaltet", "")
		return nil, err
	}))
	m.HandleFunc("GET /api/users", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		rows, err := s.db.Query(`SELECT id,name,role,totp<>'' FROM users ORDER BY name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []User{}
		for rows.Next() {
			var u User
			rows.Scan(&u.ID, &u.Name, &u.Role, &u.TOTP)
			out = append(out, u)
		}
		return out, nil
	}))
	m.HandleFunc("POST /api/users", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Name, Password, Role string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if err := checkNewUser(in.Name, in.Password); err != nil {
			return nil, err
		}
		if in.Role != "admin" && in.Role != "viewer" {
			return nil, bad("Unbekannte Rolle")
		}
		_, err := s.db.Exec(`INSERT INTO users(name,pass,role,created) VALUES(?,?,?,?)`, in.Name, hashPassword(in.Password), in.Role, now())
		if err == nil {
			s.log(r, "Benutzer angelegt", in.Name)
		}
		return nil, err
	}))
	m.HandleFunc("DELETE /api/users/{id}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		id := pathID(r)
		if id == userOf(r).ID {
			return nil, bad("Das eigene Konto lässt sich nicht löschen")
		}
		var name string
		if err := s.db.QueryRow(`DELETE FROM users WHERE id=? RETURNING name`, id).Scan(&name); err != nil {
			return nil, err
		}
		s.agents.disconnectBrowsers()
		s.log(r, "Benutzer gelöscht", name)
		return nil, nil
	}))
	m.HandleFunc("GET /api/audit", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		rows, err := s.db.Query(`SELECT ts,user,ip,action,target FROM audit ORDER BY id DESC LIMIT 300`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		type entry struct {
			TS     int64  `json:"ts"`
			User   string `json:"user"`
			IP     string `json:"ip"`
			Action string `json:"action"`
			Target string `json:"target"`
		}
		out := []entry{}
		for rows.Next() {
			var e entry
			rows.Scan(&e.TS, &e.User, &e.IP, &e.Action, &e.Target)
			out = append(out, e)
		}
		return out, nil
	}))
}
