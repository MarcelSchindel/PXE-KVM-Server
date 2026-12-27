package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Aussehen: Bild mit Textbereich links unten, die Farben sind die der Weboberfläche.
// Ein altes iPXE ohne diese Befehle zeigt dieselben Texte ohne Bild.
const menuLook = `console --x 1024 --y 768 --left 64 --right 420 --top 170 --bottom 40 --picture %s/boot.png || goto ohnebild
colour --rgb 0xf7f9fa 7 ||
colour --rgb 0x8fa3b5 6 ||
colour --rgb 0x3f7fdb 4 ||
cpair --foreground 7 --background 9 0 ||
cpair --foreground 7 --background 9 1 ||
cpair --foreground 7 --background 4 2 ||
cpair --foreground 6 --background 9 3 ||
:ohnebild
`

const query = `/boot.ipxe?mac=${netX/mac:hexhyp}&vendor=${manufacturer:uristring}&product=${product:uristring}&platform=${platform}-${buildarch}`

type menuItem struct{ id, key, text, cmd string }

// bootMenu zeigt das Startmenü. Es bleibt stehen, bis jemand etwas auswählt,
// außer in den Einstellungen ist eine Zeit für den automatischen Start von der Festplatte eingetragen.
func (s *Server) bootMenu(title, platform string) string {
	base := s.bootBase()
	groups := []struct {
		name  string
		items []menuItem
	}{{"Start", []menuItem{
		{"local", "f", "Von der Festplatte starten", ""},
		{"warten", "w", "Auf die Freigabe im Browser warten", "goto wait"},
	}}, {"Live-Systeme", nil}, {"Werkzeuge", nil}}

	arm := strings.HasSuffix(platform, "arm64")
	if imgs, err := s.images(); err == nil && !arm {
		for _, i := range imgs {
			if i.Status == "ready" && (i.Kind == "live" || i.Kind == "cachyos") && len(groups[1].items) < 6 {
				id := strconv.FormatInt(i.ID, 10)
				groups[1].items = append(groups[1].items, menuItem{"live" + id, "", menuText(i.Name), "console ||\nchain --replace " + base + query + "&live=" + id + " || goto fehler"})
			}
		}
	}
	tools := &groups[2].items
	if f := memtest(platform); f != "" {
		if _, err := os.Stat(filepath.Join(s.toolDir(), f)); err == nil {
			run := "kernel " + base + "/tools/" + f + " && boot || goto fehler"
			*tools = append(*tools, menuItem{"memtest", "m", "Speichertest (Memtest86+)", "console ||\n" + run})
		}
	}
	*tools = append(*tools,
		menuItem{"info", "i", "Geräteinfos", "goto geraet"},
		menuItem{"shell", "s", "iPXE-Konsole (exit führt zurück)", "shell ||\ngoto menue"},
		menuItem{"neu", "n", "Neustart", "reboot"},
		menuItem{"aus", "a", "Ausschalten", "poweroff || goto fehler"})

	var b strings.Builder
	fmt.Fprintf(&b, "#!ipxe\nset zeit %d\n:menue\n"+menuLook, s.pxe.settings().MenuSeconds*1000, base)
	fmt.Fprintf(&b, "menu %s || goto alt\n", menuText(title))
	for _, g := range groups {
		if len(g.items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "item --gap -- %s\n", g.name)
		for _, i := range g.items {
			if i.key != "" {
				i.id = "--key " + i.key + " " + i.id
				i.text += " [" + strings.ToUpper(i.key) + "]"
			}
			fmt.Fprintf(&b, "item %s %s\n", i.id, i.text)
		}
		b.WriteString("item --gap --\n")
	}
	b.WriteString("choose --default local --timeout ${zeit} wahl || goto local\nset zeit 0\ngoto ${wahl}\n")
	for _, g := range groups {
		for _, i := range g.items {
			if i.cmd != "" {
				fmt.Fprintf(&b, ":%s\n%s\n", i.id, i.cmd)
			}
		}
	}
	// "wait" steht für sich, damit auch das einfache Menü alter iPXE-Versionen dorthin springen kann.
	fmt.Fprintf(&b, `:wait
echo
echo Wartet auf die Freigabe im Browser.
echo Esc: Start von der Festplatte
chain --replace %s%s&wait=1 || goto fehler
:geraet
echo
echo Hersteller: ${manufacturer}
echo Modell: ${product}
echo Seriennummer: ${serial}
isset ${memsize} && echo Arbeitsspeicher: ${memsize} MB ||
echo MAC-Adresse: ${netX/mac}
echo IP-Adresse: ${netX/ip}
echo Startart: ${platform} ${buildarch}
echo
prompt Weiter mit einer Taste ... ||
goto menue
:fehler
echo
prompt --timeout 8000 Das hat nicht geklappt. Weiter mit einer Taste ... ||
goto menue
:alt
echo
echo PXE-KVM: %s
prompt --key w --timeout ${zeit} Taste W: auf die Freigabe warten. Andere Taste: Start von der Festplatte ... && goto wait ||
`, base, query, menuText(title))
	if strings.HasPrefix(platform, "pcbios") { // im Textmodus gibt es keine Umlaute
		return umlauts.Replace(b.String()) + s.toDisk()
	}
	return b.String() + s.toDisk()
}

var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss")

// menuText entfernt Zeichen, die iPXE als Platzhalter oder Befehl lesen könnte.
func menuText(t string) string {
	return clip(strings.NewReplacer("$", "", "|", "/", "&", "+", "#", "", "\\", "/").Replace(t))
}

const waitBoot = `#!ipxe
prompt --key 0x1b --timeout 4000 && goto local ||
chain --replace %s` + query + `&wait=1 ||
`

const waitFor = 15 * time.Second // so lange gilt ein Rechner nach seiner letzten Nachfrage als wartend

func (s *Server) isWaiting(mac string) bool {
	t, ok := s.waiting.Load(mac)
	return ok && time.Since(t.(time.Time)) < waitFor
}

// noJob antwortet einem Rechner, für den es (noch) nichts zu installieren gibt.
func (s *Server) noJob(w http.ResponseWriter, r *http.Request, m *Machine, mac, text string) {
	q := r.URL.Query()
	if q.Get("wait") != "" {
		s.waiting.Store(mac, time.Now())
		time.AfterFunc(waitFor+time.Second, func() { s.events.publish("discovered") }) // Anzeige beenden, wenn er nicht mehr fragt
		fmt.Fprintf(w, waitBoot, s.bootBase())
		fmt.Fprint(w, s.toDisk())
		return
	}
	s.waiting.Delete(mac)
	if id, _ := strconv.ParseInt(q.Get("live"), 10, 64); id > 0 {
		if img, err := s.image(id); err == nil && img.Status == "ready" && (img.Kind == "live" || img.Kind == "cachyos") {
			if m == nil {
				m = &Machine{Name: mac}
			}
			if b, err := s.render(ipxeScripts[img.Kind], s.vars(m, &Job{params: Params{Env: "live"}}, img)); err == nil {
				w.Write(b)
				return
			}
		}
	}
	// Direkt nach einer Installation soll das neue System von selbst starten.
	if m != nil {
		if j := s.lastJob(m.ID); j != nil && j.Status == "done" && now()-j.Updated < 600 {
			fmt.Fprint(w, s.localBoot(m.Name+", Installation fertig"))
			return
		}
	}
	fmt.Fprint(w, s.bootMenu(text, q.Get("platform")))
}

func (s *Server) toolDir() string { return filepath.Join(s.cfg.LibDir, "tools") }

// memtest nennt die passende Datei für die Startart, leer = gibt es nicht.
func memtest(platform string) string {
	switch platform {
	case "efi-x86_64":
		return "memtest.efi"
	case "pcbios-i386", "pcbios-x86_64":
		return "memtest.bin"
	}
	return ""
}
