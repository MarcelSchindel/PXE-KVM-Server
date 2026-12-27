package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Baut Festplatten in einem nachgemachten /sys auf und prüft, was das Skript daraus macht.
func TestKeepScript(t *testing.T) {
	const gb = 2097152
	type parts [][2]int // Start und Länge in GB
	for name, c := range map[string]struct {
		disks map[string]struct {
			size  int
			parts parts
		}
		want, disk string
		bios       bool
	}{
		"hinten frei": {disks: map[string]struct {
			size  int
			parts parts
		}{"sda": {100, parts{{0, 1}, {1, 50}}}, "sdb": {200, parts{{0, 190}}}}, disk: "sda"},
		"in der Mitte": {disks: map[string]struct {
			size  int
			parts parts
		}{"nvme0n1": {100, parts{{0, 1}, {1, 40}, {80, 20}}}}, disk: "nvme0n1"},
		"kein Platz": {disks: map[string]struct {
			size  int
			parts parts
		}{"sda": {100, parts{{0, 1}, {1, 90}}}}, want: "platz"},
		"nur leere": {disks: map[string]struct {
			size  int
			parts parts
		}{"sda": {100, nil}}, want: "platz"},
		"leere daneben": {disks: map[string]struct {
			size  int
			parts parts
		}{"sda": {100, parts{{0, 50}}}, "sdb": {500, nil}}, want: "leer"},
		"BIOS": {disks: map[string]struct {
			size  int
			parts parts
		}{"sda": {100, parts{{0, 50}}}}, want: "bios", bios: true},
	} {
		for _, sh := range [][]string{{"bash"}, {"busybox", "sh"}} {
			if _, err := exec.LookPath(sh[0]); err != nil {
				continue
			}
			got := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got <- r.URL.Query().Get("grund") }))
			sys := t.TempDir()
			put := func(p string, v int) {
				p = filepath.Join(sys, p)
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, []byte(strconv.Itoa(v)+"\n"), 0o644)
			}
			if !c.bios {
				os.MkdirAll(filepath.Join(sys, "firmware/efi"), 0o755)
			}
			for n, d := range c.disks {
				put("block/"+n+"/size", d.size*gb)
				put("block/"+n+"/removable", 0)
				for i, p := range d.parts {
					x := "block/" + n + "/" + n + "p" + strconv.Itoa(i+1)
					put(x+"/start", p[0]*gb)
					put(x+"/size", p[1]*gb)
				}
			}
			s := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(keepScript, "/sys/", sys+"/"), "{{.P.Disk}}", ""), "{{.Boot}}", srv.URL)
			cmd := exec.Command(sh[0], append(sh[1:], "-c", s+"echo platte=$D")...)
			var out strings.Builder
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			end := make(chan struct{})
			go func() { cmd.Wait(); close(end) }()
			select {
			case r := <-got:
				if r != c.want || failReasons[r] == "" {
					t.Errorf("%s (%s): gemeldet %q, erwartet %q", name, sh[0], r, c.want)
				}
				cmd.Process.Kill()
			case <-end:
				if c.want != "" || !strings.Contains(out.String(), "platte="+c.disk+"\n") {
					t.Errorf("%s (%s): %s", name, sh[0], out.String())
				}
			case <-time.After(10 * time.Second):
				cmd.Process.Kill()
				t.Errorf("%s (%s): hängt, %s", name, sh[0], out.String())
			}
			srv.Close()
		}
	}
}

func TestDualBootParams(t *testing.T) {
	ok := Params{Hostname: "pc", Username: "marcel", Password: "geheim-123"}
	for _, c := range []struct {
		kind string
		mod  func(*Params)
		good bool
	}{
		{"debian", func(p *Params) { p.Keep = true }, true},
		{"kickstart", func(p *Params) { p.Keep = true }, true},
		{"windows", func(p *Params) { p.Keep = true }, false},
		{"cachyos", func(p *Params) { p.Keep = true; p.Env = "kde" }, false},
		{"cachyos", func(p *Params) { p.Env = "hyprland" }, true},
		{"cachyos", func(p *Params) {}, false},
		{"debian", func(p *Params) { p.Env = "kde" }, false},
		{"windows", func(p *Params) { p.WinGB = 200 }, true},
		{"windows", func(p *Params) { p.WinGB = 20 }, false},
		{"debian", func(p *Params) { p.WinGB = 200 }, false},
	} {
		p := ok
		c.mod(&p)
		if err := p.check(c.kind); (err == nil) != c.good {
			t.Errorf("%s %+v: %v", c.kind, p, err)
		}
	}
}

// Im Dual-Boot-Modus darf in keiner Antwortdatei eine Anweisung zum Löschen stehen.
func TestKeepAnswerFiles(t *testing.T) {
	s := &Server{}
	for kind, file := range map[string]string{"debian": "preseed.cfg", "ubuntu": "user-data", "kickstart": "ks.cfg"} {
		for _, keep := range []bool{false, true} {
			v := bootVars{Boot: "http://x/boot/t", P: Params{Hostname: "pc", Username: "u", Hash: "$6$a$b", Keep: keep}}
			b, err := s.render(answerFiles[kind][file], v)
			if err != nil {
				t.Fatal(kind, err)
			}
			o := string(b)
			if got := strings.Contains(o, "OS_PROBER=false"); got != keep {
				t.Errorf("%s keep=%v: Startmenü %v", kind, keep, got)
			}
			// Ein grafisches GRUB-Menü kann einen Bildmodus hinterlassen, in dem Windows verzerrt erscheint.
			if got := strings.Contains(o, "GRUB_TERMINAL=console"); got != keep {
				t.Errorf("%s keep=%v: Textmenü %v", kind, keep, got)
			}
			if keep && (strings.Contains(o, "--all") || strings.Contains(o, "zerombr") || strings.Contains(o, "partman-auto/disk") || strings.Contains(o, "partman-auto/method") || strings.Contains(o, "new_label")) {
				t.Errorf("%s würde löschen:\n%s", kind, o)
			}
			if !strings.Contains(o, "abbruch") && !strings.Contains(o, "platz.sh") && keep {
				t.Errorf("%s prüft den freien Platz nicht", kind)
			}
		}
	}
	v := bootVars{Boot: "http://x/boot/t", P: Params{Hostname: "pc", Username: "u", Hash: "$6$a$b", Env: "kde", SSHKey: "ssh-ed25519 AAAA"}}
	b, err := s.render(answerFiles["cachyos"]["cachyos.sh"], v)
	if err != nil {
		t.Fatal(err)
	}
	if x := string(b); strings.LastIndex(x, "umask 077") > strings.LastIndex(x, "umask 022") || strings.Index(x, "umask 022") > strings.Index(x, "cachyos-installer --config") {
		t.Error("Der Installer darf die strengen Dateirechte nicht erben")
	}
	c := exec.Command("bash", "-n")
	c.Stdin = strings.NewReader(string(b))
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("cachyos.sh: %s", out)
	}
	v.P.Env = ""
	v.P.WinGB = 200
	b, err = s.render(answerFiles["windows"]["unattend.xml"], v)
	if err != nil || !strings.Contains(string(b), "<Size>204800</Size>") {
		t.Error("Windows-Größe fehlt", err)
	}
}
