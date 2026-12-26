package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/proto"
)

// Ablauf eines Auftrags: waiting (wartet auf Netzwerk-Boot) → booting (Boot-Skript
// ausgeliefert) → installing (Installer hat seine Antwortdatei geholt) → done.
// Endzustände sind done, failed und cancelled.
type Job struct {
	ID        int64      `json:"id"`
	MachineID int64      `json:"machineId"`
	ImageID   int64      `json:"imageId"`
	ImageName string     `json:"imageName"`
	Status    string     `json:"status"`
	Created   int64      `json:"created"`
	Updated   int64      `json:"updated"`
	Events    []JobEvent `json:"events"`

	token  string
	params Params
	boots  int
}

type JobEvent struct {
	TS   int64  `json:"ts"`
	Text string `json:"text"`
}

// Params sind die Angaben für die unbeaufsichtigte Installation.
type Params struct {
	Hostname   string `json:"hostname"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"` // nur für Windows gespeichert, bis der Auftrag endet
	Hash       string `json:"hash,omitempty"`
	SSHKey     string `json:"sshKey"`
	Disk       string `json:"disk"`
	ProductKey string `json:"productKey,omitempty"`
	Edition    int    `json:"edition"`
	Desktop    bool   `json:"desktop"`           // grafische Oberfläche mitinstallieren
	Env        string `json:"env,omitempty"`     // CachyOS: kde, hyprland oder live
	Keep       bool   `json:"keep,omitempty"`    // vorhandenes System behalten, nur freien Platz nutzen
	WinGB      int    `json:"winGb,omitempty"`   // Größe der Windows-Partition, 0 = ganze Platte
	OldBoot    string `json:"oldBoot,omitempty"` // ursprüngliche Boot-Reihenfolge einer Proxmox-VM
}

const activeJob = `status IN ('waiting','booting','installing')`
const jobCols = `id,machine_id,image_id,image_name,status,token,params,boots,created,updated`

func (s *Server) scanJob(r scanner) (*Job, error) {
	j := &Job{Events: []JobEvent{}}
	var p string
	if err := r.Scan(&j.ID, &j.MachineID, &j.ImageID, &j.ImageName, &j.Status, &j.token, &p, &j.boots, &j.Created, &j.Updated); err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(p), &j.params)
	return j, nil
}

func (s *Server) lastJob(machine int64) *Job {
	j, err := s.scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE machine_id=? ORDER BY id DESC LIMIT 1`, machine))
	if err != nil {
		return nil
	}
	rows, err := s.db.Query(`SELECT ts,text FROM job_events WHERE job_id=? ORDER BY id`, j.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var e JobEvent
			rows.Scan(&e.TS, &e.Text)
			j.Events = append(j.Events, e)
		}
	}
	return j
}

func (s *Server) activeJob(machine int64) *Job {
	j, err := s.scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE machine_id=? AND `+activeJob+` LIMIT 1`, machine))
	if err != nil {
		return nil
	}
	return j
}

func (s *Server) jobEvent(id int64, text string) {
	s.db.Exec(`INSERT INTO job_events(job_id,ts,text) VALUES(?,?,?)`, id, now(), text)
	s.db.Exec(`UPDATE jobs SET updated=? WHERE id=?`, now(), id)
	s.events.publish("machines")
}

// setJob wechselt den Zustand nur, solange der Auftrag noch läuft.
func (s *Server) setJob(j *Job, status, text string) bool {
	res, err := s.db.Exec(`UPDATE jobs SET status=?,updated=? WHERE id=? AND status<>? AND `+activeJob, status, now(), j.ID, status)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	if status == "done" || status == "failed" || status == "cancelled" {
		// Zugangsdaten werden danach nicht mehr gebraucht.
		clean := j.params
		clean.Password, clean.Hash, clean.ProductKey = "", "", ""
		b, _ := json.Marshal(clean)
		s.db.Exec(`UPDATE jobs SET params=? WHERE id=?`, string(b), j.ID)
		if j.params.OldBoot != "" {
			go s.pveRestoreBoot(j)
		}
	}
	s.jobEvent(j.ID, text)
	return true
}

var (
	reUnix = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	reDisk = regexp.MustCompile(`^(/dev/[a-zA-Z0-9/_:.-]+|[0-9]{1,2})?$`)
	reKey  = regexp.MustCompile(`^(ssh-(ed25519|rsa)|ecdsa-sha2-nistp\d+|sk-[a-z0-9@.-]+) [A-Za-z0-9+/=]+( [^\r\n"'\\<>&$` + "`" + `]*)?$`)
	rePKey = regexp.MustCompile(`^([A-Z0-9]{5}-){4}[A-Z0-9]{5}$`)
)

// WinMB ist die Größe der Windows-Partition in MB für die Antwortdatei.
func (p Params) WinMB() int { return p.WinGB * 1024 }

func (p *Params) check(kind string) error {
	if !reName.MatchString(p.Hostname) || kind == "windows" && len(p.Hostname) > 15 {
		return bad("Der Hostname ist ungültig (Buchstaben, Ziffern, Bindestrich; unter Windows höchstens 15 Zeichen)")
	}
	if !reUnix.MatchString(p.Username) || p.Username == "root" {
		return bad("Benutzername: Kleinbuchstaben, Ziffern, Bindestrich; nicht root")
	}
	if len(p.Password) < 8 || len(p.Password) > 120 || strings.ContainsAny(p.Password, "\r\n\x00") {
		return bad("Das Passwort für den neuen Rechner braucht mindestens 8 Zeichen")
	}
	if !reDisk.MatchString(p.Disk) {
		return bad("Festplatte: leer lassen für automatisch, sonst z. B. /dev/nvme0n1 oder unter Windows 0")
	}
	p.SSHKey = strings.TrimSpace(p.SSHKey)
	if p.SSHKey != "" && !reKey.MatchString(p.SSHKey) {
		return bad("Der SSH-Schlüssel ist ungültig. Bitte den öffentlichen Schlüssel in einer Zeile einfügen")
	}
	p.ProductKey = strings.ToUpper(strings.TrimSpace(p.ProductKey))
	if p.ProductKey != "" && !rePKey.MatchString(p.ProductKey) {
		return bad("Der Produktschlüssel ist ungültig")
	}
	if p.Edition < 1 {
		p.Edition = 1
	}
	if p.Keep && kind != "debian" && kind != "ubuntu" && kind != "kickstart" {
		return bad("Dieses Image kann ein vorhandenes System nicht automatisch behalten")
	}
	if p.WinGB != 0 && (kind != "windows" || p.WinGB < 64 || p.WinGB > 16000) {
		return bad("Größe für Windows: mindestens 64 GB, leer für die ganze Festplatte")
	}
	if kind == "cachyos" && p.Env != "kde" && p.Env != "hyprland" || kind != "cachyos" && p.Env != "" {
		return bad("Bitte KDE oder Hyprland wählen")
	}
	return nil
}

func (s *Server) jobRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/machines/{id}/install", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		x, err := s.machine(pathID(r))
		if err != nil {
			return nil, err
		}
		var in struct {
			ImageID int64  `json:"imageId"`
			Params  Params `json:"params"`
			Start   bool   `json:"start"`
			Confirm string `json:"confirm"`
		}
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if !strings.EqualFold(in.Confirm, x.Name) {
			return nil, bad("Zur Bestätigung bitte den Namen des Rechners eingeben")
		}
		img, err := s.image(in.ImageID)
		if err != nil {
			return nil, err
		}
		if img.Status != "ready" || !img.netboot() {
			return nil, bad("Dieses Image lässt sich nicht per Netzwerk installieren")
		}
		if x.MAC == "" {
			return nil, bad("Für die Installation fehlt die MAC-Adresse des Rechners")
		}
		if !s.pxe.enabled() {
			return nil, bad("Der PXE-Server ist ausgeschaltet. Bitte unter Einstellungen einschalten")
		}
		if x.Job != nil && (x.Job.Status == "waiting" || x.Job.Status == "booting" || x.Job.Status == "installing") {
			return nil, bad("Für diesen Rechner läuft schon eine Installation")
		}
		in.Params.OldBoot = ""
		if img.Kind == "live" || img.Kind == "cachyos" && in.Params.Env == "live" { // Live-Systeme fragen selbst nach allem
			in.Params = Params{Hostname: x.Name, Env: in.Params.Env}
		} else if err := in.Params.check(img.Kind); err != nil {
			return nil, err
		}
		if img.Kind != "windows" && in.Params.Password != "" {
			in.Params.Hash, in.Params.Password = shadowHash(in.Params.Password), ""
		}
		p, _ := json.Marshal(in.Params)
		res, err := s.db.Exec(`INSERT INTO jobs(machine_id,image_id,image_name,status,token,params,created,updated) VALUES(?,?,?,'waiting',?,?,?,?)`,
			x.ID, img.ID, img.Name, randHex(24), string(p), now(), now())
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		s.log(r, "Installation gestartet: "+img.Name, x.Name)
		s.jobEvent(id, "Auftrag angelegt, wartet auf den Netzwerk-Boot")
		if in.Start {
			go s.startInstall(x, id)
		}
		return nil, nil
	}))
	m.HandleFunc("POST /api/machines/{id}/job/cancel", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		j := s.activeJob(pathID(r))
		if j == nil {
			return nil, bad("Es läuft keine Installation")
		}
		s.setJob(j, "cancelled", "Abgebrochen. Der Rechner startet wieder von seiner Festplatte")
		s.log(r, "Installation abgebrochen: "+j.ImageName, fmt.Sprint(j.MachineID))
		return nil, nil
	}))
	m.HandleFunc("POST /api/machines/{id}/job/done", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if j := s.activeJob(pathID(r)); j != nil {
			s.setJob(j, "done", "Von Hand als fertig markiert")
		}
		return nil, nil
	}))
}

// startInstall bringt den Rechner ins Netzwerk-Boot: Neustart, dann die Boot-Taste.
func (s *Server) startInstall(x *Machine, job int64) {
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Minute)
	defer cancel()
	ev := func(t string) { s.jobEvent(job, t) }
	if x.Console != "proxmox" && s.isWaiting(x.MAC) {
		ev("Der Rechner wartet schon auf die Freigabe, die Installation beginnt gleich")
		return
	}
	switch x.Console {
	case "agent":
		st := s.agents.status(x.ID)
		if st == nil {
			ev("Die KVM-Box ist nicht verbunden. Bitte den Rechner von Hand per Netzwerk starten")
			return
		}
		if !st.HasATX {
			ev("Keine Power-Steuerung angeschlossen. Bitte den Rechner jetzt neu starten, die Boot-Taste wird gedrückt")
		} else {
			action := "reset"
			if st.Power == "off" {
				action = "on"
			}
			if err := s.powerDo(ctx, x, action); err != nil {
				ev("Neustart fehlgeschlagen: " + err.Error())
				return
			}
			ev(map[string]string{"on": "Rechner eingeschaltet", "reset": "Rechner neu gestartet"}[action])
		}
		if steps := x.Profile.steps(); steps != nil {
			if err := s.agents.call(ctx, x.ID, proto.TypeKeys, proto.Keys{Steps: steps}, nil); err != nil {
				ev("Boot-Taste fehlgeschlagen: " + err.Error())
				return
			}
			ev("Boot-Taste gesendet")
		}
	case "proxmox":
		if err := s.pveNetboot(ctx, x, job); err != nil {
			ev("Proxmox: " + err.Error())
			return
		}
		ev("VM per Netzwerk gestartet")
	default:
		if err := s.powerDo(ctx, x, "on"); err != nil {
			ev("Wake-on-LAN fehlgeschlagen: " + err.Error())
			return
		}
		ev("Wake-on-LAN gesendet. Läuft der Rechner schon, bitte von Hand neu starten")
	}
}

// watchJobs beendet Aufträge, bei denen sich nichts mehr tut.
func (s *Server) watchJobs(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		rows, err := s.db.Query(`SELECT `+jobCols+` FROM jobs WHERE `+activeJob+` AND updated<?`, now()-4*3600)
		if err != nil {
			continue
		}
		var js []*Job
		for rows.Next() {
			if j, err := s.scanJob(rows); err == nil {
				js = append(js, j)
			}
		}
		rows.Close()
		for _, j := range js {
			s.setJob(j, "failed", "Seit 4 Stunden keine Rückmeldung, Auftrag beendet")
		}
	}
}

func hostOnly(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return h
}
