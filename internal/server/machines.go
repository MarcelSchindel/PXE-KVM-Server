package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/proto"
)

// Profile beschreibt, wie der Rechner ins Netzwerk-Boot kommt.
type Profile struct {
	BootKey   int   `json:"bootKey"`   // USB-HID-Usage, 0 = keine Taste
	DelaySec  int   `json:"delaySec"`  // Pause nach dem Einschalten
	RepeatSec int   `json:"repeatSec"` // so lange wird die Taste wiederholt gedrückt
	Then      []int `json:"then"`      // Tasten danach, z. B. Pfeil runter, Enter
}

func (p Profile) steps() []proto.KeyStep {
	if p.BootKey == 0 {
		return nil
	}
	st := []proto.KeyStep{{AfterMS: p.DelaySec * 1000}, {Keys: []byte{byte(p.BootKey)}, Repeat: max(1, p.RepeatSec*4), IntervalMS: 220, AfterMS: 2500}}
	for _, k := range p.Then {
		st = append(st, proto.KeyStep{Keys: []byte{byte(k)}, AfterMS: 400})
	}
	return st
}

type Machine struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	MAC      string        `json:"mac"`
	IP       string        `json:"ip"`
	Console  string        `json:"console"` // none, agent, proxmox
	Node     string        `json:"node"`
	VMID     int           `json:"vmid"`
	Profile  Profile       `json:"profile"`
	Notes    string        `json:"notes"`
	Demo     bool          `json:"demo"`
	LastSeen int64         `json:"lastSeen"`
	Agent    *proto.Status `json:"agent"`
	Job      *Job          `json:"job"`
}

const machineCols = `id,name,COALESCE(mac,''),ip,console,node,vmid,profile,notes,demo,last_seen`

type scanner interface{ Scan(...any) error }

func (s *Server) scanMachine(r scanner) (*Machine, error) {
	m := &Machine{}
	var prof string
	if err := r.Scan(&m.ID, &m.Name, &m.MAC, &m.IP, &m.Console, &m.Node, &m.VMID, &prof, &m.Notes, &m.Demo, &m.LastSeen); err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(prof), &m.Profile)
	if m.Profile.Then == nil {
		m.Profile.Then = []int{}
	}
	return m, nil
}

func (s *Server) machine(id int64) (*Machine, error) {
	m, err := s.scanMachine(s.db.QueryRow(`SELECT `+machineCols+` FROM machines WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	m.Agent = s.agents.status(id)
	m.Job = s.lastJob(id)
	return m, nil
}

var reName = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func normMAC(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	h, err := net.ParseMAC(v)
	if err != nil || len(h) != 6 {
		return "", bad("Die MAC-Adresse ist ungültig, Beispiel: 52:54:00:12:34:56")
	}
	return h.String(), nil
}

func (m *Machine) check() error {
	if !reName.MatchString(m.Name) {
		return bad("Name: nur Buchstaben, Ziffern und Bindestriche, er wird auch als Hostname benutzt")
	}
	var err error
	if m.MAC, err = normMAC(m.MAC); err != nil {
		return err
	}
	p := &m.Profile
	if p.BootKey < 0 || p.BootKey > 0xE7 || p.DelaySec < 0 || p.DelaySec > 60 || p.RepeatSec < 0 || p.RepeatSec > 60 || len(p.Then) > 20 {
		return bad("Das Boot-Profil enthält ungültige Werte")
	}
	for _, k := range p.Then {
		if k <= 0 || k > 0xE7 {
			return bad("Das Boot-Profil enthält ungültige Tasten")
		}
	}
	switch m.Console {
	case "none", "agent":
		m.Node, m.VMID = "", 0
	case "proxmox":
		if !reName.MatchString(m.Node) || m.VMID < 100 {
			return bad("Für eine Proxmox-VM fehlen Node oder VM-ID")
		}
	default:
		return bad("Unbekannte Konsolenart")
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Server) machineRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/machines", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		rows, err := s.db.Query(`SELECT ` + machineCols + ` FROM machines ORDER BY name`)
		if err != nil {
			return nil, err
		}
		out := []*Machine{}
		for rows.Next() {
			x, err := s.scanMachine(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, x)
		}
		rows.Close()
		for _, x := range out {
			x.Agent, x.Job = s.agents.status(x.ID), s.lastJob(x.ID)
		}
		return out, nil
	}))
	m.HandleFunc("GET /api/discovered", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		rows, err := s.db.Query(`SELECT mac,ip,vendor,product,platform,seen FROM discovered ORDER BY seen DESC LIMIT 50`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		type d struct {
			MAC      string `json:"mac"`
			IP       string `json:"ip"`
			Vendor   string `json:"vendor"`
			Product  string `json:"product"`
			Platform string `json:"platform"`
			Seen     int64  `json:"seen"`
			Waiting  bool   `json:"waiting"` // steht an und wartet auf die Freigabe
		}
		out := []d{}
		for rows.Next() {
			var x d
			rows.Scan(&x.MAC, &x.IP, &x.Vendor, &x.Product, &x.Platform, &x.Seen)
			x.Waiting = s.isWaiting(x.MAC)
			out = append(out, x)
		}
		return out, nil
	}))
	m.HandleFunc("POST /api/machines", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		in := &Machine{}
		if err := readJSON(r, in); err != nil {
			return nil, err
		}
		if in.Demo {
			in.Console, in.MAC = "agent", ""
			var n int
			s.db.QueryRow(`SELECT COUNT(*) FROM machines WHERE demo=1`).Scan(&n)
			if n > 0 {
				return nil, bad("Der Demo-Rechner ist schon angelegt")
			}
		}
		if err := in.check(); err != nil {
			return nil, err
		}
		prof, _ := json.Marshal(in.Profile)
		tok, hash := "", ""
		if in.Console == "agent" {
			tok = randHex(32)
			hash = sha256Hex(tok)
		}
		res, err := s.db.Exec(`INSERT INTO machines(name,mac,console,node,vmid,agent_hash,profile,notes,demo,created) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			in.Name, nullable(in.MAC), in.Console, in.Node, in.VMID, hash, string(prof), in.Notes, in.Demo, now())
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		s.db.Exec(`DELETE FROM discovered WHERE mac=?`, in.MAC)
		s.log(r, "Rechner angelegt", in.Name)
		s.events.publish("machines")
		out := map[string]any{"id": id}
		if in.Demo {
			s.startDemo()
		} else if tok != "" {
			out["command"] = s.enrollCommand(tok)
		}
		return out, nil
	}))
	m.HandleFunc("GET /api/machines/{id}", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.machine(pathID(r))
	}))
	m.HandleFunc("PUT /api/machines/{id}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		old, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		in := &Machine{}
		if err := readJSON(r, in); err != nil {
			return nil, err
		}
		if old.Demo {
			in.Console = "agent"
		}
		if err := in.check(); err != nil {
			return nil, err
		}
		prof, _ := json.Marshal(in.Profile)
		_, err = s.db.Exec(`UPDATE machines SET name=?,mac=?,console=?,node=?,vmid=?,profile=?,notes=? WHERE id=?`,
			in.Name, nullable(in.MAC), in.Console, in.Node, in.VMID, string(prof), in.Notes, old.ID)
		if err != nil {
			return nil, err
		}
		if in.Console != "agent" {
			s.agents.drop(old.ID)
		}
		s.log(r, "Rechner geändert", in.Name)
		s.events.publish("machines")
		return nil, nil
	}))
	m.HandleFunc("DELETE /api/machines/{id}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		if _, err := s.db.Exec(`DELETE FROM machines WHERE id=?`, x.ID); err != nil {
			return nil, err
		}
		if x.Demo {
			s.stopDemo()
		}
		s.agents.drop(x.ID)
		s.log(r, "Rechner entfernt", x.Name)
		s.events.publish("machines")
		return nil, nil
	}))
	// Neuer Zugang für die KVM-Box, der alte ist sofort ungültig.
	m.HandleFunc("POST /api/machines/{id}/enroll", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		if x.Console != "agent" || x.Demo {
			return nil, bad(errNoBox.Error())
		}
		tok := randHex(32)
		if _, err := s.db.Exec(`UPDATE machines SET agent_hash=? WHERE id=?`, sha256Hex(tok), x.ID); err != nil {
			return nil, err
		}
		s.agents.drop(x.ID)
		s.log(r, "Neuer Zugang für KVM-Box", x.Name)
		return map[string]string{"command": s.enrollCommand(tok)}, nil
	}))
	m.HandleFunc("POST /api/machines/{id}/offer", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		var in proto.Offer
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		in.ReadOnly = userOf(r).Role != "admin"
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var out proto.Answer
		if err := s.agents.call(ctx, x.ID, proto.TypeOffer, in, &out); err != nil {
			return nil, err
		}
		s.log(r, "Konsole geöffnet", x.Name)
		return out, nil
	}))
	m.HandleFunc("POST /api/machines/{id}/power", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		var in proto.Power
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		label := map[string]string{"on": "Eingeschaltet", "press": "Power-Taste gedrückt", "off": "Hart ausgeschaltet", "reset": "Reset"}[in.Action]
		if label == "" {
			return nil, bad("Unbekannte Aktion")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := s.powerDo(ctx, x, in.Action); err != nil {
			return nil, err
		}
		s.log(r, label, x.Name)
		return nil, nil
	}))
	m.HandleFunc("POST /api/machines/{id}/media", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		var in struct {
			ImageID int64 `json:"imageId"`
			CDROM   bool  `json:"cdrom"`
		}
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		img, err := s.image(in.ImageID)
		if err != nil {
			return nil, err
		}
		if img.Spec.Disk == "" || img.Status != "ready" {
			return nil, bad("Dieses Image lässt sich nicht als Laufwerk einlegen")
		}
		if s.agents.get(x.ID) == nil {
			return nil, apiError{503, "Die KVM-Box ist nicht verbunden"}
		}
		s.log(r, "Laufwerk eingelegt: "+img.Name, x.Name)
		// Das Laden kann Minuten dauern, der Fortschritt kommt über den Status.
		go func() {
			ctx, cancel := context.WithTimeout(s.ctx, 2*time.Hour)
			defer cancel()
			if err := s.agents.call(ctx, x.ID, proto.TypeMount, s.mountMsg(img, in.CDROM), nil); err != nil {
				s.audit("System", "", "Einlegen fehlgeschlagen: "+err.Error(), x.Name)
				s.events.publish("error:" + x.Name + ": " + err.Error())
			}
			s.events.publish("machines")
		}()
		return nil, nil
	}))
	m.HandleFunc("DELETE /api/machines/{id}/media", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return nil, s.agents.call(r.Context(), pathID(r), proto.TypeEject, nil, nil)
	}))
}

func (s *Server) powerDo(ctx context.Context, x *Machine, action string) error {
	switch x.Console {
	case "agent":
		return s.agents.call(ctx, x.ID, proto.TypePower, proto.Power{Action: action}, nil)
	case "proxmox":
		return s.pvePower(ctx, x, action)
	}
	if action == "on" {
		if x.MAC == "" {
			return bad("Für Wake-on-LAN fehlt die MAC-Adresse")
		}
		return wakeOnLAN(x.MAC)
	}
	return bad("Ohne KVM-Box ist nur Einschalten per Wake-on-LAN möglich")
}

func wakeOnLAN(mac string) error {
	h, err := net.ParseMAC(mac)
	if err != nil {
		return err
	}
	p := []byte{255, 255, 255, 255, 255, 255}
	for i := 0; i < 16; i++ {
		p = append(p, h...)
	}
	dst := net.IPv4bcast
	if _, n, _ := primaryIface(); n != nil {
		dst = make(net.IP, 4)
		for i := range dst {
			dst[i] = n.IP.To4()[i] | ^n.Mask[i]
		}
	}
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: dst, Port: 9})
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Write(p)
	return err
}
