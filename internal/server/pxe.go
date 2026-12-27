package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type pxeSettings struct {
	Enabled bool   `json:"enabled"`
	Iface   string `json:"iface"` // leer = Schnittstelle mit der Standardroute
	// Sekunden, bis das Startmenü von selbst von der Festplatte startet. 0 = es bleibt stehen.
	MenuSeconds int `json:"menuSeconds"`
}

// pxe betreibt dnsmasq als ProxyDHCP: Der vorhandene DHCP-Server vergibt weiter
// die Adressen, dnsmasq ergänzt nur die Angaben zum Netzwerk-Boot.
type pxe struct {
	s      *Server
	mu     sync.Mutex
	wake   chan struct{}
	log    []string
	err    string
	active bool
}

func (p *pxe) settings() pxeSettings {
	var v pxeSettings
	p.s.setting("pxe", &v)
	return v
}

func (p *pxe) enabled() bool { return p.settings().Enabled }

func (p *pxe) note(l string) {
	p.mu.Lock()
	p.log = append(p.log, time.Now().Format("15:04:05 ")+l)
	if len(p.log) > 200 {
		p.log = p.log[len(p.log)-200:]
	}
	p.mu.Unlock()
}

func (p *pxe) state(active bool, err string) {
	p.mu.Lock()
	ch := p.active != active || p.err != err
	p.active, p.err = active, err
	p.mu.Unlock()
	if ch {
		p.s.events.publish("settings")
	}
}

func (p *pxe) run(ctx context.Context) {
	p.mu.Lock()
	p.wake = make(chan struct{}, 1)
	p.mu.Unlock()
	for ctx.Err() == nil {
		if !p.enabled() {
			p.state(false, "")
			select {
			case <-ctx.Done():
			case <-p.wake:
			}
			continue
		}
		err := p.serve(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Error("PXE", "err", err)
			p.note(err.Error())
			p.state(false, err.Error())
			select {
			case <-ctx.Done():
			case <-p.wake:
			case <-time.After(10 * time.Second):
			}
		}
	}
}

const autoexec = `#!ipxe
isset ${netX/ip} || dhcp || goto wait
:load
chain --replace %s/boot.ipxe?mac=${netX/mac:hexhyp}&vendor=${manufacturer:uristring}&product=${product:uristring}&platform=${platform}-${buildarch} || goto wait
exit 0
:wait
echo PXE-KVM nicht erreichbar, neuer Versuch in 3 Sekunden (Strg+B: iPXE-Konsole)
sleep 3
dhcp ||
goto load
`

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

func (p *pxe) prepareTFTP() (string, error) {
	root := filepath.Join(p.s.cfg.DataDir, "tftp")
	os.Chmod(root, 0o755)
	os.MkdirAll(filepath.Join(root, "arm64"), 0o755)
	script := []byte(fmt.Sprintf(autoexec, p.s.bootBase()))
	for _, d := range []string{"", "arm64"} {
		if err := os.WriteFile(filepath.Join(root, d, "autoexec.ipxe"), script, 0o644); err != nil {
			return "", err
		}
	}
	// Gibt ein fremder DHCP-Server die Boot-Datei vor, sucht der Shim nach "ipxe.efi".
	for dst, src := range map[string]string{"undionly.kpxe": "undionly.kpxe",
		"snponly.efi": "snponly.efi", "ipxe.efi": "snponly.efi", "snponly-shim.efi": "snponly-shim.efi",
		"arm64/snponly.efi": "arm64/snponly.efi", "arm64/ipxe.efi": "arm64/snponly.efi", "arm64/snponly-shim.efi": "arm64/snponly-shim.efi"} {
		if err := copyFile(filepath.Join(p.s.cfg.LibDir, "ipxe", src), filepath.Join(root, dst)); err != nil {
			return "", fmt.Errorf("Boot-Datei fehlt: %w", err)
		}
	}
	return root, nil
}

// Die eigene IP in dhcp-boot ist Pflicht: Ohne sie verwirft iPXE die Antwort.
func dnsmasqConfig(iface string, ip net.IP, n *net.IPNet, root, bootURL string) string {
	return fmt.Sprintf(`# von PXE-KVM erzeugt
port=0
interface=%s
bind-interfaces
no-resolv
no-hosts
log-dhcp
log-facility=-
dhcp-range=%s,proxy,%s
enable-tftp
tftp-root=%s
tftp-no-fail
dhcp-userclass=set:ipxe,iPXE
dhcp-boot=tag:ipxe,%s,pxekvm,%s
pxe-service=tag:!ipxe,x86PC,"PXE-KVM",undionly.kpxe
pxe-service=tag:!ipxe,X86-64_EFI,"PXE-KVM",snponly-shim.efi
pxe-service=tag:!ipxe,BC_EFI,"PXE-KVM",snponly-shim.efi
pxe-service=tag:!ipxe,ARM64_EFI,"PXE-KVM",arm64/snponly-shim.efi
`, iface, n.IP, net.IP(n.Mask), root, bootURL, ip)
}

func (p *pxe) serve(ctx context.Context) error {
	set := p.settings()
	ip, n, name := primaryIface()
	if set.Iface != "" {
		ip, n, name = ifaceAddr(set.Iface)
	}
	if ip == nil {
		return fmt.Errorf("Netzwerkschnittstelle %q hat keine IPv4-Adresse", name)
	}
	root, err := p.prepareTFTP()
	if err != nil {
		return err
	}
	conf := filepath.Join(p.s.cfg.DataDir, "dnsmasq.conf")
	if err := os.WriteFile(conf, []byte(dnsmasqConfig(name, ip, n, root, p.s.bootBase()+"/start.ipxe")), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("dnsmasq", "--test", "--conf-file="+conf).CombinedOutput(); err != nil {
		return fmt.Errorf("dnsmasq: %s", bytes.TrimSpace(out))
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{"--keep-in-foreground", "--conf-file=" + conf, "--pid-file=", "--dhcp-leasefile=/dev/null"}
	cmd := exec.CommandContext(cctx, "dnsmasq", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return err
	}
	p.note("PXE-Server gestartet auf " + name + " (" + ip.String() + ")")
	p.state(true, "")
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			l := sc.Text()
			if i := strings.Index(l, "]: "); i > 0 {
				l = l[i+3:]
			}
			p.note(l)
		}
	}()
	stopped := false
	go func() {
		select {
		case <-cctx.Done():
		case <-p.wake:
			stopped = true
			cancel()
		}
	}()
	err = cmd.Wait()
	pw.Close()
	if ctx.Err() != nil || stopped {
		return nil
	}
	p.mu.Lock()
	last := ""
	if len(p.log) > 0 {
		last = p.log[len(p.log)-1]
	}
	p.mu.Unlock()
	return fmt.Errorf("dnsmasq beendet (%v): %s", err, last)
}

func freeSpace(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func (s *Server) settingsRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/settings/pxe", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		p := s.pxe
		set := p.settings()
		ifs := []map[string]string{}
		all, _ := net.Interfaces()
		for _, i := range all {
			if ip, n, _ := ifaceAddr(i.Name); ip != nil && i.Flags&net.FlagLoopback == 0 {
				ifs = append(ifs, map[string]string{"name": i.Name, "net": n.String(), "ip": ip.String()})
			}
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return map[string]any{"enabled": set.Enabled, "iface": set.Iface, "menuSeconds": set.MenuSeconds, "ifaces": ifs, "active": p.active,
			"error": p.err, "log": append([]string{}, p.log...), "host": s.host(), "uefiFile": "snponly-shim.efi", "biosFile": "undionly.kpxe"}, nil
	}))
	m.HandleFunc("PUT /api/settings/pxe", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in pxeSettings
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if in.Iface != "" {
			if ip, _, _ := ifaceAddr(in.Iface); ip == nil {
				return nil, bad("Diese Schnittstelle gibt es nicht oder sie hat keine Adresse")
			}
		}
		if in.MenuSeconds < 0 || in.MenuSeconds > 600 {
			return nil, bad("Startmenü: 0 bis 600 Sekunden")
		}
		if err := s.saveSetting("pxe", in); err != nil {
			return nil, err
		}
		s.log(r, map[bool]string{true: "PXE-Server eingeschaltet", false: "PXE-Server ausgeschaltet"}[in.Enabled], in.Iface)
		s.pxe.mu.Lock()
		wake := s.pxe.wake
		s.pxe.mu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
		return nil, nil
	}))
}
