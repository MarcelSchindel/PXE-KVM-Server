package server

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// catalogEntry ist eine Vorlage, die der Server selbst beim Hersteller lädt.
type catalogEntry struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Group string `json:"group"` // auto: installiert ohne Fragen, live: Live-System, windows: Testversion
	Note  string `json:"note,omitempty"`
	Page  string `json:"page,omitempty"`  // Seite des Herstellers mit den Bedingungen
	Langs bool   `json:"langs,omitempty"` // auf Deutsch und Englisch erhältlich

	base string
	load func(*Server, context.Context, *Image, catalogEntry, string) error
}

const (
	evalPage = "https://www.microsoft.com/de-de/evalcenter/download-"
	fwlink   = "https://go.microsoft.com/fwlink/?linkid="
)

var catalog = []catalogEntry{
	{Key: "debian-13", Name: "Debian 13 (trixie)", Kind: "debian", Group: "auto", load: loadDebian, base: "https://deb.debian.org/debian/dists/trixie/main/installer-amd64/current/images"},
	{Key: "debian-12", Name: "Debian 12 (bookworm)", Kind: "debian", Group: "auto", load: loadDebian, base: "https://deb.debian.org/debian/dists/bookworm/main/installer-amd64/current/images"},
	{Key: "ubuntu-26.04", Name: "Ubuntu 26.04 LTS", Kind: "ubuntu", Group: "auto", load: loadUbuntu, base: "https://releases.ubuntu.com/26.04", Note: "braucht zum Installieren mindestens 6 GB RAM, besser 8"},
	{Key: "ubuntu-24.04", Name: "Ubuntu 24.04 LTS", Kind: "ubuntu", Group: "auto", load: loadUbuntu, base: "https://releases.ubuntu.com/24.04", Note: "braucht zum Installieren mehr als 8 GB RAM, besser 26.04 nehmen"},
	{Key: "fedora", Name: "Fedora", Kind: "kickstart", Group: "auto", load: loadFedora, base: "https://dl.fedoraproject.org/pub/fedora/linux/releases", Note: "neueste Version, braucht mindestens 4 GB RAM, mit Oberfläche mehr (geprüft mit 11 GB)"},
	{Key: "almalinux-10", Name: "AlmaLinux 10", Kind: "kickstart", Group: "auto", load: loadEL, base: "https://repo.almalinux.org/almalinux/10", Note: "braucht mindestens 4 GB RAM und eine CPU ab etwa 2013"},
	{Key: "almalinux-9", Name: "AlmaLinux 9", Kind: "kickstart", Group: "auto", load: loadEL, base: "https://repo.almalinux.org/almalinux/9", Note: "braucht mindestens 4 GB RAM"},
	{Key: "rocky-10", Name: "Rocky Linux 10", Kind: "kickstart", Group: "auto", load: loadEL, base: "https://dl.rockylinux.org/pub/rocky/10", Note: "braucht mindestens 4 GB RAM und eine CPU ab etwa 2013"},
	{Key: "rocky-9", Name: "Rocky Linux 9", Kind: "kickstart", Group: "auto", load: loadEL, base: "https://dl.rockylinux.org/pub/rocky/9", Note: "braucht mindestens 4 GB RAM"},
	{Key: "centos-stream-10", Name: "CentOS Stream 10", Kind: "kickstart", Group: "auto", load: loadEL, base: "https://mirror.stream.centos.org/10-stream", Note: "braucht mindestens 4 GB RAM und eine CPU ab etwa 2013"},
	{Key: "kali", Name: "Kali Linux", Kind: "debian", Group: "auto", load: loadKali, base: "https://http.kali.org/kali/dists/kali-rolling/main/installer-amd64/current/images", Note: "mit den Standardwerkzeugen, Festplatte ab 30 GB, Secure Boot muss aus sein"},

	{Key: "cachyos", Name: "CachyOS", Kind: "cachyos", Group: "auto", load: loadCachy, base: "https://mirror.cachyos.org/ISO/desktop", Note: "mit KDE oder Hyprland, braucht mindestens 8 GB RAM, Secure Boot muss aus sein"},
	{Key: "mint", Name: "Linux Mint Cinnamon", Kind: "live", Group: "live", load: loadMint, base: "https://mirrors.kernel.org/linuxmint/stable", Note: "neueste Version, braucht mindestens 6 GB RAM"},
	{Key: "arch", Name: "Arch Linux", Kind: "live", Group: "live", load: loadArch, base: "https://geo.mirror.pkgbuild.com/iso/latest", Note: "Secure Boot muss aus sein, braucht mindestens 4 GB RAM"},

	{Key: "win11", Name: "Windows 11 Enterprise", Kind: "windows", Group: "windows", Langs: true, load: loadWindows, base: "2382603 2382600", Page: evalPage + "windows-11-enterprise", Note: "90 Tage"},
	{Key: "win11-ltsc", Name: "Windows 11 Enterprise LTSC", Kind: "windows", Group: "windows", Langs: true, load: loadWindows, base: "2288932 2289029", Page: evalPage + "windows-11-enterprise", Note: "90 Tage"},
	{Key: "server-2025", Name: "Windows Server 2025", Kind: "windows", Group: "windows", Langs: true, load: loadWindows, base: "2345827 2345730", Page: evalPage + "windows-server-2025", Note: "180 Tage"},
	{Key: "server-2022", Name: "Windows Server 2022", Kind: "windows", Group: "windows", Langs: true, load: loadWindows, base: "2195280 2195280", Page: evalPage + "windows-server-2022", Note: "180 Tage"},
	{Key: "server-2019", Name: "Windows Server 2019", Kind: "windows", Group: "windows", Langs: true, load: loadWindows, base: "2195167 2195167", Page: evalPage + "windows-server-2019", Note: "180 Tage"},
}

func findCatalog(key string) *catalogEntry {
	for i := range catalog {
		if catalog[i].Key == key {
			return &catalog[i]
		}
	}
	return nil
}

func (s *Server) startCatalog(c catalogEntry, lang string) (*Image, error) {
	name := c.Name
	if c.Langs {
		name += map[string]string{"en": ", Englisch"}[lang]
		if lang != "en" {
			lang = "de"
			name += ", Deutsch"
		}
	}
	i, err := s.newImage(name, c.Kind, Spec{Key: c.Key + map[bool]string{true: "-" + lang}[c.Langs]})
	if err != nil {
		return nil, err
	}
	s.background(i, func(ctx context.Context) error { return c.load(s, ctx, i, c, lang) })
	return i, nil
}

type part struct{ src, dst, sum string }

// fetchAll lädt mehrere Dateien und gibt das Image frei.
func (s *Server) fetchAll(ctx context.Context, i *Image, base string, parts []part) error {
	var total int64
	for _, p := range parts {
		n, err := s.fetch(ctx, i, base+"/"+p.src, p.dst, p.sum)
		if err != nil {
			return err
		}
		total += n
	}
	i.Size, i.SHA256, i.Status = total, "", "ready"
	return s.saveImage(i)
}

func exact(name string) *regexp.Regexp { return regexp.MustCompile("^" + regexp.QuoteMeta(name) + "$") }

func loadDebian(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	sums, err := fetchText(ctx, c.base+"/SHA256SUMS")
	if err != nil {
		return err
	}
	var parts []part
	for _, f := range [][2]string{{"linux", "linux"}, {"initrd.gz", "initrd.gz"}, {"bootnetx64.efi", "shimx64.efi"}} {
		src := "netboot/debian-installer/amd64/" + f[0]
		sum, _ := sumFor(sums, exact(src))
		if sum == "" {
			if f[1] == "shimx64.efi" {
				continue // nur für Secure Boot nötig
			}
			return fmt.Errorf("keine Prüfsumme für %s", src)
		}
		parts = append(parts, part{src, f[1], sum})
	}
	return s.fetchAll(ctx, i, c.base, parts)
}

func loadKali(s *Server, ctx context.Context, i *Image, c catalogEntry, l string) error {
	i.Spec.Distro = "kali"
	return loadDebian(s, ctx, i, c, l)
}

// loadISO sucht ein ISO in der Prüfsummenliste, lädt es und bereitet es auf.
func (s *Server) loadISO(ctx context.Context, i *Image, base, list, pattern string) error {
	sums, err := fetchText(ctx, base+"/"+list)
	if err != nil {
		return err
	}
	sum, file := sumFor(sums, regexp.MustCompile(pattern))
	if file == "" {
		return errors.New("kein passendes Image in der Prüfsummenliste gefunden")
	}
	if i.Size, err = s.fetch(ctx, i, base+"/"+file, "image.iso", sum); err != nil {
		return err
	}
	return s.prepareISO(ctx, i)
}

func loadUbuntu(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	return s.loadISO(ctx, i, c.base, "SHA256SUMS", `^ubuntu-[\d.]+-live-server-amd64\.iso$`)
}

func loadArch(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	return s.loadISO(ctx, i, c.base, "sha256sums.txt", `^archlinux-x86_64\.iso$`)
}

var reVersionDir = regexp.MustCompile(`href="(?:[^"]*/)?(\d+(?:\.\d+)?)/"`)

// versions liest die Versionsordner einer Verzeichnisseite, neueste zuerst.
func versions(html string) []string {
	seen, out := map[string]bool{}, []string{}
	for _, m := range reVersionDir.FindAllStringSubmatch(html, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	num := func(v string) (int, int) {
		a, b, _ := strings.Cut(v, ".")
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return x, y
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := num(out[i])
		c, d := num(out[j])
		return a > c || a == c && b > d
	})
	return out
}

func loadMint(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	html, err := fetchText(ctx, c.base+"/")
	if err != nil {
		return err
	}
	vs := versions(html)
	if len(vs) == 0 {
		return errors.New("keine Version von Linux Mint gefunden")
	}
	for _, v := range vs[:min(3, len(vs))] { // ein neuer Ordner kann vor der Veröffentlichung noch leer sein
		if _, err = fetchText(ctx, c.base+"/"+v+"/sha256sum.txt"); err == nil {
			s.renameImage(i, "Linux Mint "+v+" Cinnamon")
			return s.loadISO(ctx, i, c.base+"/"+v, "sha256sum.txt", `^linuxmint-[\d.]+-cinnamon-64bit\.iso$`)
		}
	}
	return err
}

func loadCachy(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	html, err := fetchText(ctx, c.base+"/")
	if err != nil {
		return err
	}
	vs := versions(html)
	if len(vs) == 0 {
		return errors.New("keine Version von CachyOS gefunden")
	}
	i.Spec.DropISO = true
	for _, v := range vs[:min(3, len(vs))] {
		iso := "cachyos-desktop-linux-" + v + ".iso"
		if _, err = fetchText(ctx, c.base+"/"+v+"/"+iso+".sha256"); err == nil {
			s.renameImage(i, "CachyOS "+v)
			return s.loadISO(ctx, i, c.base+"/"+v, iso+".sha256", "^"+regexp.QuoteMeta(iso)+"$")
		}
	}
	return err
}

// treeSums liest die Prüfsummen aus der .treeinfo eines Installationsbaums.
func treeSums(text string) map[string]string {
	out, in := map[string]string{}, false
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "[checksums]"
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if sum, sha := strings.CutPrefix(strings.TrimSpace(v), "sha256:"); in && ok && sha {
			out[strings.TrimSpace(k)] = sum
		}
	}
	return out
}

// loadTree lädt den Netzwerk-Installer von Fedora und den RHEL-Verwandten.
func (s *Server) loadTree(ctx context.Context, i *Image, tree string) error {
	info, err := fetchText(ctx, tree+"/.treeinfo")
	if err != nil {
		return err
	}
	sums := treeSums(info)
	var parts []part
	for _, f := range [][2]string{{"images/pxeboot/vmlinuz", "vmlinuz"}, {"images/pxeboot/initrd.img", "initrd.img"}, {"images/install.img", "images/install.img"}} {
		if sums[f[0]] == "" {
			return fmt.Errorf("keine Prüfsumme für %s", f[0])
		}
		parts = append(parts, part{f[0], f[1], sums[f[0]]})
	}
	// Für den Shim nennt .treeinfo keine Prüfsumme. Er ist von Microsoft signiert, das prüft Secure Boot.
	parts = append(parts, part{"EFI/BOOT/BOOTX64.EFI", "shimx64.efi", ""})
	return s.fetchAll(ctx, i, tree, parts)
}

func loadEL(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	tree := c.base + "/BaseOS/x86_64/os"
	i.Spec.Distro = "el"
	i.Spec.Source = `url --url="` + tree + `/"` + "\n" + `repo --name=AppStream --baseurl="` + c.base + `/AppStream/x86_64/os/"`
	return s.loadTree(ctx, i, tree)
}

func loadFedora(s *Server, ctx context.Context, i *Image, c catalogEntry, _ string) error {
	html, err := fetchText(ctx, c.base+"/")
	if err != nil {
		return err
	}
	vs := versions(html)
	if len(vs) == 0 {
		return errors.New("keine Version von Fedora gefunden")
	}
	s.renameImage(i, "Fedora "+vs[0])
	i.Spec.Distro = "fedora"
	i.Spec.Source = fmt.Sprintf(`url --metalink="https://mirrors.fedoraproject.org/metalink?repo=fedora-%s&arch=x86_64"`, vs[0])
	return s.loadTree(ctx, i, c.base+"/"+vs[0]+"/Server/x86_64/os")
}

func (s *Server) renameImage(i *Image, name string) {
	i.Name = name
	s.db.Exec(`UPDATE images SET name=? WHERE id=?`, name, i.ID)
	s.events.publish("images")
}

func windowsLink(c catalogEntry, lang string) string {
	de, en, _ := strings.Cut(c.base, " ")
	if lang == "en" {
		return fwlink + en + "&clcid=0x409&culture=en-us&country=us"
	}
	return fwlink + de + "&clcid=0x407&culture=de-de&country=de"
}

// checkWindowsLink folgt der Weiterleitung und prüft, dass dahinter das erwartete ISO liegt.
func checkWindowsLink(ctx context.Context, link, lang string) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := fetchClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	resp.Body.Close()
	u := resp.Request.URL
	file := strings.ToLower(path.Base(u.Path))
	want := map[string]string{"en": "en-us"}[lang]
	if want == "" {
		want = "de-de"
	}
	if resp.StatusCode != 200 || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".microsoft.com") || !strings.HasSuffix(file, ".iso") || !strings.Contains(file, want) {
		return u.String(), 0, errors.New("Microsoft liefert unter diesem Link gerade kein passendes ISO. Bitte von Hand laden und hochladen")
	}
	return u.String(), resp.ContentLength, nil
}

func loadWindows(s *Server, ctx context.Context, i *Image, c catalogEntry, lang string) error {
	u, size, err := checkWindowsLink(ctx, windowsLink(c, lang), lang)
	if err != nil {
		return err
	}
	// ISO und entpackte Dateien liegen kurz nebeneinander.
	if free := freeSpace(s.cfg.DataDir); free > 0 && 2*size+1<<30 > free {
		return fmt.Errorf("Zu wenig Speicherplatz: Zum Entpacken müssen %d GB frei sein", (2*size+1<<30)>>30+1)
	}
	if i.Size, err = s.fetch(ctx, i, u, "image.iso", ""); err != nil {
		return err
	}
	i.Spec.DropISO = true
	return s.prepareISO(ctx, i)
}

// Edition ist eine installierbare Ausgabe in einem Windows-Image.
type Edition struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Core  bool   `json:"core,omitempty"` // ohne grafische Oberfläche
}

// wimInfo liest Ausgaben und Sprache aus der Beschreibung am Ende einer WIM- oder ESD-Datei.
func wimInfo(file string) ([]Edition, string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	head := make([]byte, 0x60)
	if _, err := io.ReadFull(f, head); err != nil || string(head[:5]) != "MSWIM" {
		return nil, "", errors.New("keine WIM-Datei")
	}
	size := binary.LittleEndian.Uint64(head[0x48:]) & (1<<56 - 1)
	off := binary.LittleEndian.Uint64(head[0x50:])
	if size < 4 || size > 16<<20 {
		return nil, "", errors.New("WIM-Beschreibung unlesbar")
	}
	raw := make([]byte, size)
	if _, err := f.ReadAt(raw, int64(off)); err != nil {
		return nil, "", err
	}
	u16 := make([]uint16, len(raw)/2)
	for k := range u16 {
		u16[k] = binary.LittleEndian.Uint16(raw[2*k:])
	}
	var w struct {
		Images []struct {
			Index   int    `xml:"INDEX,attr"`
			Name    string `xml:"NAME"`
			Display string `xml:"DISPLAYNAME"`
			Type    string `xml:"WINDOWS>INSTALLATIONTYPE"`
			Lang    string `xml:"WINDOWS>LANGUAGES>DEFAULT"`
		} `xml:"IMAGE"`
	}
	if err := xml.Unmarshal([]byte(strings.TrimPrefix(string(utf16.Decode(u16)), "\ufeff")), &w); err != nil {
		return nil, "", err
	}
	var out []Edition
	lang := ""
	for _, i := range w.Images {
		name := i.Display
		if name == "" {
			name = i.Name
		}
		out = append(out, Edition{i.Index, name, strings.Contains(i.Type, "Core")})
		if lang == "" && reLang.MatchString(i.Lang) {
			lang = i.Lang
		}
	}
	return out, lang, nil
}

var reLang = regexp.MustCompile(`^[a-z]{2,3}-[A-Za-z0-9-]{2,10}$`)

// readWindows ergänzt Ausgaben und Sprache eines entpackten Windows-Images.
func (s *Server) readWindows(i *Image, root string) {
	for _, n := range []string{"install.wim", "install.esd", "install.swm"} {
		if p := findPath(root, "sources/"+n); p != "" {
			if ed, lang, err := wimInfo(filepath.Join(root, p)); err == nil {
				i.Spec.Editions, i.Spec.Lang = ed, lang
			}
			return
		}
	}
}
