package agent

import (
	"fmt"
	"image"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font/basicfont"
)

// Sim ist ein simulierter Rechner: Er reagiert auf Power, Tastatur und Maus und
// liefert ein Bild. Damit lässt sich die komplette Konsole ohne Hardware testen.
type Sim struct {
	mu      sync.Mutex
	power   bool
	booted  time.Time
	screen  string // post, setup, menu, os
	lines   []string
	input   string
	prev    [8]byte
	caps    bool
	x, y    int
	buttons byte
	media   string
	sel     int
	base    []byte // statischer Bildinhalt
	dirty   bool
}

const (
	simW, simH = 1280, 720
	cellW      = 14
	cellH      = 26
)

func NewSim() *Sim { return &Sim{dirty: true, x: simW / 2, y: simH / 2} }

func (s *Sim) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.power {
		return "on"
	}
	return "off"
}

func (s *Sim) Do(action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch action {
	case "on":
		if !s.power {
			s.boot()
		}
	case "press":
		if s.power {
			s.power = false
		} else {
			s.boot()
		}
	case "off":
		s.power = false
	case "reset":
		if s.power {
			s.boot()
		}
	}
	s.dirty = true
	return nil
}

func (s *Sim) boot() {
	s.power, s.booted, s.screen, s.lines, s.input = true, time.Now(), "post", nil, ""
}

func (s *Sim) SetMedia(path string) {
	s.mu.Lock()
	s.media, s.dirty = path, true
	s.mu.Unlock()
}

func (s *Sim) Keyboard(r [8]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range r[2:] {
		if k != 0 && indexByte(s.prev[2:], k) < 0 && s.power {
			s.key(k, r[0]&0x22 != 0)
		}
	}
	s.prev = r
}

func (s *Sim) key(k byte, shift bool) {
	s.dirty = true
	switch s.screen {
	case "post":
		switch k {
		case 0x3b, 0x4c: // F2, Entf
			s.screen = "setup"
		case 0x45: // F12
			s.screen, s.sel = "menu", 0
		}
	case "setup":
		if k == 0x29 {
			s.boot()
		}
	case "menu":
		switch k {
		case 0x51:
			s.sel = (s.sel + 1) % 3
		case 0x52:
			s.sel = (s.sel + 2) % 3
		case 0x28:
			names := []string{"Festplatte", "Netzwerk (PXE)", "USB-Laufwerk"}
			s.toOS("Gestartet von: " + names[s.sel])
		case 0x29:
			s.boot()
		}
	case "os":
		switch k {
		case 0x28:
			s.run()
		case 0x2a:
			if n := len(s.input); n > 0 {
				s.input = s.input[:n-1]
			}
		case 0x39:
			s.caps = !s.caps
		default:
			if c := usChar(k, shift != s.caps && k <= 0x1d || shift && k > 0x1d); c != 0 && len(s.input) < 70 {
				s.input += string(c)
			}
		}
	}
}

func (s *Sim) toOS(first string) {
	s.screen = "os"
	s.lines = []string{first, "Simulierter Rechner. Befehle: help, clear, reboot, poweroff", ""}
	s.dirty = true
}

func (s *Sim) run() {
	cmd := strings.TrimSpace(s.input)
	s.lines = append(s.lines, "$ "+s.input)
	s.input = ""
	switch cmd {
	case "":
	case "help":
		s.lines = append(s.lines, "help, clear, reboot, poweroff")
	case "clear":
		s.lines = nil
	case "reboot":
		s.boot()
	case "poweroff":
		s.power = false
	default:
		s.lines = append(s.lines, cmd+": Befehl nicht gefunden")
	}
	if n := len(s.lines); n > 20 {
		s.lines = s.lines[n-20:]
	}
}

func (s *Sim) AbsMouse(b byte, x, y uint16, _ int8) {
	s.mu.Lock()
	s.buttons, s.x, s.y = b, int(x)*(simW-1)/32767, int(y)*(simH-1)/32767
	s.mu.Unlock()
}

func (s *Sim) RelMouse(b byte, dx, dy, _ int8) {
	s.mu.Lock()
	s.buttons, s.x, s.y = b, max(0, min(simW-1, s.x+int(dx))), max(0, min(simH-1, s.y+int(dy)))
	s.mu.Unlock()
}

type yuv struct{ y, u, v byte }

var (
	cBlack  = yuv{16, 128, 128}
	cWhite  = yuv{225, 128, 128}
	cGray   = yuv{140, 128, 128}
	cBlue   = yuv{50, 175, 112}
	cYellow = yuv{190, 50, 145}
	cGreen  = yuv{150, 90, 80}
	cRed    = yuv{110, 100, 200}
)

func fill(f []byte, x, y, w, h int, c yuv) {
	x0, y0, x1, y1 := max(0, x), max(0, y), min(simW, x+w), min(simH, y+h)
	u0 := simW * simH
	v0 := u0 + u0/4
	for j := y0; j < y1; j++ {
		row := f[j*simW+x0 : j*simW+x1]
		for i := range row {
			row[i] = c.y
		}
		if j%2 == 0 {
			for i := x0 / 2; i < (x1+1)/2; i++ {
				o := j/2*simW/2 + i
				f[u0+o], f[v0+o] = c.u, c.v
			}
		}
	}
}

func text(f []byte, col, row int, str string, c yuv) {
	face := basicfont.Face7x13
	mask := face.Mask.(*image.Alpha)
	x := col * cellW
	for _, r := range str {
		// basicfont kennt nur ASCII
		idx := int(r) - 32
		if r < 32 || r > 126 {
			idx = int('?') - 32
		}
		for gy := 0; gy < 13; gy++ {
			for gx := 0; gx < 6; gx++ {
				if mask.AlphaAt(gx, idx*13+gy).A > 127 {
					fill(f, x+gx*2, row*cellH+gy*2, 2, 2, c)
				}
			}
		}
		x += cellW
	}
}

func (s *Sim) redraw() {
	if s.base == nil {
		s.base = make([]byte, simW*simH*3/2)
	}
	b := s.base
	switch s.screen {
	case "post":
		fill(b, 0, 0, simW, simH, cBlack)
		text(b, 3, 2, "PXE-KVM Demo BIOS 1.0", cWhite)
		text(b, 3, 4, "CPU: Simulated 4 Core      RAM: 16384 MB OK", cGray)
		m := "leer"
		if s.media != "" {
			m = s.media
		}
		text(b, 3, 5, "USB-Laufwerk: "+m, cGray)
		text(b, 3, 24, "F2 Setup    F12 Boot-Menue", cYellow)
	case "setup":
		fill(b, 0, 0, simW, simH, cBlue)
		fill(b, 0, 0, simW, cellH*2, cGray)
		text(b, 3, 0, "BIOS Setup", cBlack)
		text(b, 3, 4, "Boot-Reihenfolge     [Netzwerk, Festplatte]", cWhite)
		text(b, 3, 5, "Secure Boot          [An]", cWhite)
		text(b, 3, 6, "Virtualisierung      [An]", cWhite)
		text(b, 3, 25, "Esc Beenden und neu starten", cYellow)
	case "menu":
		fill(b, 0, 0, simW, simH, cBlack)
		fill(b, 380, 220, 520, 220, cBlue)
		text(b, 30, 9, "Boot-Menue", cYellow)
		for i, n := range []string{"Festplatte", "Netzwerk (PXE)", "USB-Laufwerk"} {
			c := cWhite
			if i == s.sel {
				fill(b, 410, (11+i)*cellH, 460, cellH, cGray)
				c = cBlack
			}
			text(b, 30, 11+i, n, c)
		}
	case "os":
		fill(b, 0, 0, simW, simH, cBlack)
		for i, l := range s.lines {
			text(b, 1, 1+i, l, cWhite)
		}
		text(b, 1, 1+len(s.lines), "$ "+s.input+"_", cGreen)
	}
	s.dirty = false
}

// frame zeichnet ein Bild. Unten rechts liegt ein Zeitstempel als Balkencode,
// mit dem die Tests die Verzögerung bis in den Browser messen.
func (s *Sim) frame(dst []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.screen == "post" && time.Since(s.booted) > 6*time.Second {
		s.toOS("Gestartet von: Festplatte")
	}
	if s.dirty {
		s.redraw()
	}
	copy(dst, s.base)
	now := time.Now()
	text(dst, 78, 0, now.Format("15:04:05.000"), cGray)
	c := cWhite
	if s.buttons != 0 {
		c = cRed
	}
	fill(dst, s.x, s.y, 4, 18, c)
	fill(dst, s.x, s.y, 14, 4, c)
	ms := uint32(now.UnixMilli())
	for i := 0; i < 32; i++ {
		c := cBlack
		if ms>>(31-i)&1 == 1 {
			c = cWhite
		}
		fill(dst, simW-32*8+i*8, simH-8, 8, 8, c)
	}
}

// Run schreibt Rohbilder (yuv420p), bis das Ziel schließt oder der Rechner aus ist.
func (s *Sim) Run(w io.Writer, fps int) error {
	t := time.NewTicker(time.Second / time.Duration(fps))
	defer t.Stop()
	buf := make([]byte, simW*simH*3/2)
	for range t.C {
		if s.State() == "off" {
			return fmt.Errorf("simulierter Rechner ist aus")
		}
		s.frame(buf)
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

func usChar(k byte, shift bool) byte {
	switch {
	case k >= 0x04 && k <= 0x1d:
		if shift {
			return 'A' + k - 4
		}
		return 'a' + k - 4
	case k >= 0x1e && k <= 0x38:
		const lo, hi = "1234567890\x00\x00\x00\x00 -=[]\\\x00;'`,./", "!@#$%^&*()\x00\x00\x00\x00 _+{}|\x00:\"~<>?"
		if shift {
			return hi[k-0x1e]
		}
		return lo[k-0x1e]
	}
	return 0
}
