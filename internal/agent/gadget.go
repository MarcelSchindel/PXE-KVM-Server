package agent

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// HID-Beschreibungen. Die Tastatur nutzt das Boot-Protokoll, damit sie auch im BIOS geht.
var (
	keyboardDesc = []byte{
		0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, 0x05, 0x07, 0x19, 0xe0, 0x29, 0xe7, 0x15, 0x00, 0x25, 0x01,
		0x75, 0x01, 0x95, 0x08, 0x81, 0x02, 0x95, 0x01, 0x75, 0x08, 0x81, 0x03, 0x95, 0x05, 0x75, 0x01,
		0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x91, 0x02, 0x95, 0x01, 0x75, 0x03, 0x91, 0x03, 0x95, 0x06,
		0x75, 0x08, 0x15, 0x00, 0x26, 0xff, 0x00, 0x05, 0x07, 0x19, 0x00, 0x2a, 0xff, 0x00, 0x81, 0x00, 0xc0}
	absMouseDesc = []byte{
		0x05, 0x01, 0x09, 0x02, 0xa1, 0x01, 0x09, 0x01, 0xa1, 0x00,
		0x05, 0x09, 0x19, 0x01, 0x29, 0x05, 0x15, 0x00, 0x25, 0x01, 0x95, 0x05, 0x75, 0x01, 0x81, 0x02,
		0x95, 0x01, 0x75, 0x03, 0x81, 0x03,
		0x05, 0x01, 0x09, 0x30, 0x09, 0x31, 0x16, 0x00, 0x00, 0x26, 0xff, 0x7f, 0x75, 0x10, 0x95, 0x02, 0x81, 0x02,
		0x09, 0x38, 0x15, 0x81, 0x25, 0x7f, 0x75, 0x08, 0x95, 0x01, 0x81, 0x06, 0xc0, 0xc0}
	relMouseDesc = []byte{
		0x05, 0x01, 0x09, 0x02, 0xa1, 0x01, 0x09, 0x01, 0xa1, 0x00,
		0x05, 0x09, 0x19, 0x01, 0x29, 0x05, 0x15, 0x00, 0x25, 0x01, 0x95, 0x05, 0x75, 0x01, 0x81, 0x02,
		0x95, 0x01, 0x75, 0x03, 0x81, 0x03,
		0x05, 0x01, 0x09, 0x30, 0x09, 0x31, 0x09, 0x38, 0x15, 0x81, 0x25, 0x7f, 0x75, 0x08, 0x95, 0x03, 0x81, 0x06, 0xc0, 0xc0}
)

// Gadget meldet die Box am Zielrechner als Tastatur, zwei Mäuse und USB-Laufwerk an.
type Gadget struct {
	root, udcDir, devDir string
	dir                  string
	kbd, abs, rel        *hidDev
	mu                   sync.Mutex
}

func NewGadget() *Gadget {
	return newGadget("/sys/kernel/config/usb_gadget", "/sys/class/udc", "/dev")
}

func newGadget(root, udc, dev string) *Gadget {
	return &Gadget{root: root, udcDir: udc, devDir: dev, dir: filepath.Join(root, "pxekvm")}
}

func (g *Gadget) write(rel, val string) error {
	if err := os.WriteFile(filepath.Join(g.dir, rel), []byte(val), 0o644); err != nil {
		return fmt.Errorf("USB-Gadget %s: %w", rel, err)
	}
	return nil
}

func (g *Gadget) Setup() error {
	if _, err := os.Stat(g.root); err != nil {
		return errors.New("USB-Gadget nicht verfügbar: Kernelmodul libcomposite laden und configfs einhängen")
	}
	if _, err := os.Stat(g.dir); err == nil {
		g.write("UDC", "\n") // trennen, danach dieselbe Konfiguration weiterverwenden
	}
	var errs []error
	mk := func(p string) { errs = append(errs, os.MkdirAll(filepath.Join(g.dir, p), 0o755)) }
	wr := func(p, v string) { errs = append(errs, g.write(p, v)) }
	mk("")
	wr("idVendor", "0x1d6b") // Linux Foundation
	wr("idProduct", "0x0104")
	wr("bcdDevice", "0x0100")
	wr("bcdUSB", "0x0200")
	mk("strings/0x409")
	wr("strings/0x409/serialnumber", "pxekvm-1")
	wr("strings/0x409/manufacturer", "PXE-KVM")
	wr("strings/0x409/product", "PXE-KVM Console")
	mk("configs/c.1/strings/0x409")
	wr("configs/c.1/strings/0x409/configuration", "KVM")
	wr("configs/c.1/MaxPower", "250")
	wr("configs/c.1/bmAttributes", "0xa0") // Remote-Wakeup, weckt aus dem Standby
	hid := func(name string, desc []byte, sub, proto, length int) {
		f := "functions/hid." + name
		mk(f)
		if _, err := os.Lstat(filepath.Join(g.dir, "configs/c.1/hid."+name)); err == nil {
			return // schon verlinkt, Attribute sind dann gesperrt
		}
		wr(f+"/subclass", fmt.Sprint(sub))
		wr(f+"/protocol", fmt.Sprint(proto))
		wr(f+"/report_length", fmt.Sprint(length))
		wr(f+"/report_desc", string(desc))
		errs = append(errs, g.link("hid."+name))
	}
	hid("kbd", keyboardDesc, 1, 1, 8)
	hid("abs", absMouseDesc, 0, 0, 6)
	hid("rel", relMouseDesc, 1, 2, 4)
	mk("functions/mass_storage.0/lun.0")
	wr("functions/mass_storage.0/lun.0/removable", "1")
	if _, err := os.Lstat(filepath.Join(g.dir, "configs/c.1/mass_storage.0")); err != nil {
		wr("functions/mass_storage.0/lun.0/ro", "1")
		errs = append(errs, g.link("mass_storage.0"))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	udc, err := g.udc()
	if err != nil {
		return err
	}
	if err := g.write("UDC", udc); err != nil {
		return err
	}
	g.kbd, g.abs, g.rel = g.hidDev("kbd"), g.hidDev("abs"), g.hidDev("rel")
	return nil
}

func (g *Gadget) link(fn string) error {
	return os.Symlink(filepath.Join(g.dir, "functions", fn), filepath.Join(g.dir, "configs/c.1", fn))
}

func (g *Gadget) udc() (string, error) {
	es, _ := os.ReadDir(g.udcDir)
	if len(es) == 0 {
		return "", errors.New("kein USB-Anschluss im Gerätemodus gefunden (OTG-Port nötig, ggf. Device-Tree-Overlay aktivieren)")
	}
	return es[0].Name(), nil
}

// Connected meldet, ob der Zielrechner die USB-Geräte eingerichtet hat.
func (g *Gadget) Connected() bool {
	u, err := g.udc()
	if err != nil {
		return false
	}
	b, _ := os.ReadFile(filepath.Join(g.udcDir, u, "state"))
	return strings.TrimSpace(string(b)) == "configured"
}

func (g *Gadget) hidDev(name string) *hidDev {
	b, _ := os.ReadFile(filepath.Join(g.dir, "functions/hid."+name, "dev"))
	_, minor, _ := strings.Cut(strings.TrimSpace(string(b)), ":")
	return &hidDev{path: filepath.Join(g.devDir, "hidg"+minor)}
}

func (g *Gadget) Keyboard(r [8]byte) { g.kbd.write(r[:], true) }
func (g *Gadget) AbsMouse(b byte, x, y uint16, w int8) {
	g.abs.write([]byte{b, byte(x), byte(x >> 8), byte(y), byte(y >> 8), byte(w)}, w != 0)
}
func (g *Gadget) RelMouse(b byte, dx, dy, w int8) {
	g.rel.write([]byte{b, byte(dx), byte(dy), byte(w)}, dx == 0 && dy == 0)
}

// SetMedia legt eine Datei ein; ein leerer Pfad wirft aus.
func (g *Gadget) SetMedia(path string, cdrom bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	const lun = "functions/mass_storage.0/lun.0/"
	if _, err := os.Stat(filepath.Join(g.dir, lun, "forced_eject")); err == nil {
		g.write(lun+"forced_eject", "1") // auch wenn der Zielrechner das Medium gesperrt hat
	}
	if err := g.write(lun+"file", "\n"); err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	v := "0"
	if cdrom {
		v = "1"
	}
	if err := g.write(lun+"cdrom", v); err != nil {
		return err
	}
	return g.write(lun+"file", path)
}

type hidDev struct {
	path string
	mu   sync.Mutex
	fd   int
	open bool
}

// write sendet einen Report. Fragt der Zielrechner nicht ab (aus oder im Neustart),
// werden Mausbewegungen sofort verworfen und Tasten kurz nachversucht.
func (d *hidDev) write(b []byte, important bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.open {
		fd, err := syscall.Open(d.path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			slog.Debug("HID öffnen", "dev", d.path, "err", err)
			return
		}
		d.fd, d.open = fd, true
	}
	tries := 4
	if important {
		tries = 60
	}
	for i := 0; i < tries; i++ {
		_, err := syscall.Write(d.fd, b)
		if err == nil {
			return
		}
		if err != syscall.EAGAIN && err != syscall.EINTR {
			syscall.Close(d.fd)
			d.open = false
			return
		}
		time.Sleep(500 * time.Microsecond)
	}
}
