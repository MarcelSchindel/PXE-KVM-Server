package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type rec struct {
	keys [][8]byte
	abs  [][4]int
	rel  [][3]int
}

func (r *rec) Keyboard(k [8]byte) { r.keys = append(r.keys, k) }
func (r *rec) AbsMouse(b byte, x, y uint16, w int8) {
	r.abs = append(r.abs, [4]int{int(b), int(x), int(y), int(w)})
}
func (r *rec) RelMouse(b byte, dx, dy, w int8) {
	r.rel = append(r.rel, [3]int{int(b), int(dx), int(dy)})
}

func TestInput(t *testing.T) {
	r := &rec{}
	in := NewInput(r)
	s := in.Session()
	s.Handle([]byte{1, 0xE1, 1}) // Shift
	s.Handle([]byte{1, 0x04, 1}) // A
	if r.keys[1] != [8]byte{2, 0, 4} {
		t.Fatalf("Report %v", r.keys[1])
	}
	s.Handle([]byte{6})
	if r.keys[2] != [8]byte{} {
		t.Fatal("nicht alles gelöst")
	}
	s.Handle([]byte{2, 0, 0, 0, 5, 0x10, 0, 0x20, 0})
	s.Handle([]byte{2, 0, 0, 0, 4, 0, 0, 0, 0}) // überholt
	if len(r.abs) != 1 {
		t.Fatal("überholte Bewegung wurde nicht verworfen")
	}
	s.Handle([]byte{3, 0, 0, 0, 6, 1, 0x10, 0, 0x20, 0})
	if r.abs[1] != [4]int{1, 0x1000, 0x2000, 0} {
		t.Fatal(r.abs[1])
	}
	s.Handle([]byte{7, 0, 200, 0xff, 0xff}) // dx=200 dy=-1
	if len(r.rel) != 2 || r.rel[0][1] != 127 || r.rel[1][1] != 73 || r.rel[0][2] != -1 {
		t.Fatal(r.rel)
	}
	for _, b := range [][]byte{{}, {1}, {2, 1}, {3}, {7, 1}, {99}} {
		s.Handle(b) // darf nicht abstürzen
	}
}

func TestGadget(t *testing.T) {
	tmp := t.TempDir()
	udc := filepath.Join(tmp, "udc")
	os.MkdirAll(filepath.Join(udc, "fe800000.usb"), 0o755)
	os.WriteFile(filepath.Join(udc, "fe800000.usb/state"), []byte("configured\n"), 0o644)
	root := filepath.Join(tmp, "gadget")
	os.MkdirAll(root, 0o755)
	g := newGadget(root, udc, tmp)
	if err := g.Setup(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(g.dir, "UDC")); string(b) != "fe800000.usb" {
		t.Fatal(string(b))
	}
	if !g.Connected() {
		t.Fatal("nicht verbunden")
	}
	if err := g.Setup(); err != nil {
		t.Fatal("zweiter Start:", err)
	}
	if err := g.SetMedia("/x.iso", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(g.dir, "functions/mass_storage.0/lun.0/file")); string(b) != "/x.iso" {
		t.Fatal(string(b))
	}
}

func TestTimings(t *testing.T) {
	s := parseTimings("\tActive width: 1920\n\tActive height: 1080\n\tPixelclock: 148500000 Hz (60.00 frames per second)\n")
	if s != (Signal{true, 1920, 1080, 60}) {
		t.Fatal(s)
	}
}

func TestEDID(t *testing.T) {
	if _, err := exec.LookPath("edid-decode"); err != nil {
		t.Skip("edid-decode fehlt")
	}
	for _, hz := range []int{50, 60} {
		cmd := exec.Command("edid-decode", "--check")
		cmd.Stdin = strings.NewReader(string(buildEDID(hz)))
		out, _ := cmd.CombinedOutput()
		if strings.Contains(string(out), "Failures:") || !strings.Contains(string(out), "1920x1080") {
			t.Errorf("%d Hz:\n%s", hz, out)
		}
	}
}
