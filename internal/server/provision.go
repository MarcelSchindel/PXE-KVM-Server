package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
)

// Provision richtet einen frisch installierten Server ohne Browser ein. Die
// Angaben kommen als Zeilen SCHLUESSEL=Wert, damit Passwörter nicht in der
// Prozessliste stehen. Vorhandene Konten werden nie verändert.
func (s *Server) Provision(in io.Reader, out io.Writer) error {
	v := map[string]string{}
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		if k, val, ok := strings.Cut(sc.Text(), "="); ok {
			v[k] = val
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if name := v["ADMIN_NAME"]; name != "" {
		if s.userCount() > 0 {
			fmt.Fprintln(out, "Konto: bereits vorhanden, bleibt unverändert")
		} else {
			if err := checkNewUser(name, v["ADMIN_PASSWORD"]); err != nil {
				return err
			}
			if _, err := s.db.Exec(`INSERT INTO users(name,pass,role,created) VALUES(?,?,'admin',?)`, name, hashPassword(v["ADMIN_PASSWORD"]), now()); err != nil {
				return err
			}
			s.prepareSetup() // entfernt den Einrichtungscode
			fmt.Fprintln(out, "Konto: "+name+" angelegt")
		}
	}
	if v["PXE"] == "1" {
		if err := s.saveSetting("pxe", pxeSettings{Enabled: true}); err != nil {
			return err
		}
		fmt.Fprintln(out, "PXE: eingeschaltet")
	}
	if v["IMAGES"] != "" {
		if err := s.saveSetting("preload", strings.Split(v["IMAGES"], ",")); err != nil {
			return err
		}
		fmt.Fprintln(out, "Images: werden nach dem Start geladen")
	}
	s.audit("Setup", "", "Automatisch eingerichtet", "")
	if v["PVE_URL"] != "" {
		p := pveSettings{URL: v["PVE_URL"], TokenID: v["PVE_TOKEN_ID"], Secret: v["PVE_SECRET"], Fingerprint: v["PVE_FINGERPRINT"]}
		if err := s.saveSetting("proxmox", p); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := p.call(ctx, "GET", "/version", nil, nil); err != nil {
			fmt.Fprintln(out, "Proxmox: gespeichert, aber die Prüfung schlug fehl: "+err.Error())
			return errProvisionPartly
		}
		fmt.Fprintln(out, "Proxmox: verbunden")
	}
	return nil
}

var errProvisionPartly = errors.New("nicht alles ließ sich prüfen")

// preload lädt die beim Einrichten gewählten Vorlagen genau einmal.
func (s *Server) preload() {
	var keys []string
	if !s.setting("preload", &keys) {
		return
	}
	s.db.Exec(`DELETE FROM settings WHERE key='preload'`)
	for _, k := range keys {
		for _, c := range catalog {
			if c.Key != k {
				continue
			}
			i, err := s.newImage(c.Name, c.Kind, Spec{})
			if err != nil {
				slog.Error("Vorlage", "name", c.Name, "err", err)
				continue
			}
			s.background(i, func(ctx context.Context) error { return s.loadCatalog(ctx, i, c) })
		}
	}
}
