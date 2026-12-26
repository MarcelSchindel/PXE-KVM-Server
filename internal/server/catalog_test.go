package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func fakeWIM(t *testing.T, file, xmlText string) {
	u := utf16.Encode([]rune("\ufeff" + xmlText))
	b := make([]byte, 0xd0+2*len(u))
	copy(b, "MSWIM\x00\x00\x00")
	binary.LittleEndian.PutUint64(b[0x48:], uint64(2*len(u))|2<<56)
	binary.LittleEndian.PutUint64(b[0x50:], 0xd0)
	for k, v := range u {
		binary.LittleEndian.PutUint16(b[0xd0+2*k:], v)
	}
	os.MkdirAll(filepath.Dir(file), 0o755)
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWimInfo(t *testing.T) {
	f := filepath.Join(t.TempDir(), "install.wim")
	img := func(i int, n, typ string) string {
		return fmt.Sprintf(`<IMAGE INDEX="%d"><NAME>x</NAME><DISPLAYNAME>%s</DISPLAYNAME><WINDOWS><INSTALLATIONTYPE>%s</INSTALLATIONTYPE><LANGUAGES><LANGUAGE>de-DE</LANGUAGE><DEFAULT>de-DE</DEFAULT></LANGUAGES></WINDOWS></IMAGE>`, i, n, typ)
	}
	fakeWIM(t, f, "<WIM>"+img(1, "Standard", "Server Core")+img(2, "Standard (Desktopdarstellung)", "Server")+"</WIM>")
	ed, lang, err := wimInfo(f)
	if err != nil || lang != "de-DE" || len(ed) != 2 || !ed[0].Core || ed[1].Core || ed[1].Index != 2 {
		t.Fatal(ed, lang, err)
	}
	os.WriteFile(f, []byte("nichts"), 0o644)
	if _, _, err := wimInfo(f); err == nil {
		t.Error("kaputte Datei angenommen")
	}
}

func TestVersions(t *testing.T) {
	v := versions(`<a href="../">..</a><a href="9/">9/</a><a href="44/">44/</a><a href="45/">x</a><a href="test/">test</a><a href="22.10/"><a href="22.3/">`)
	if strings.Join(v, " ") != "45 44 22.10 22.3 9" {
		t.Error(v)
	}
}

func wait(t *testing.T, s *Server, id int64) *Image {
	t.Helper()
	for range 200 {
		if i, _ := s.image(id); i != nil && (i.Status == "ready" || i.Status == "error") {
			return i
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("Image wird nicht fertig")
	return nil
}

func TestCatalogLoad(t *testing.T) {
	retryWait = time.Millisecond
	e := setup(t)
	files := map[string][]byte{}
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	vm, rd, st := []byte("kernel"), []byte("initrd"), bytes.Repeat([]byte("stage2"), 50000)
	tree := "/f/45/Server/x86_64/os/"
	files["/f/"] = []byte(`<a href="44/">44</a><a href="45/">45</a>`)
	files[tree+"images/pxeboot/vmlinuz"], files[tree+"images/pxeboot/initrd.img"], files[tree+"images/install.img"] = vm, rd, st
	files[tree+"EFI/BOOT/BOOTX64.EFI"] = []byte("shim")
	files[tree+".treeinfo"] = []byte("[checksums]\nimages/install.img = sha256:" + sum(st) + "\nimages/pxeboot/initrd.img = sha256:" + sum(rd) + "\nimages/pxeboot/vmlinuz = sha256:" + sum(vm) + "\n[general]\narch = x86_64\n")
	drops := 0
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "install.img") && r.Header.Get("Range") == "" { // Verbindung bricht mittendrin ab
			drops++
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Write(b[:100000])
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	}))
	defer web.Close()
	c := *findCatalog("fedora")
	c.base = web.URL + "/f"
	i, err := e.s.startCatalog(c, "")
	if err != nil {
		t.Fatal(err)
	}
	i = wait(t, e.s, i.ID)
	if i.Status != "ready" || i.Name != "Fedora 45" || drops != 1 || i.Spec.Key != "fedora" || !strings.Contains(i.Spec.Source, "repo=fedora-45&") {
		t.Fatalf("%+v %d", i, drops)
	}
	if s := e.get(fmt.Sprintf("/files/%d/images/install.img", i.ID)); s != "200 "+string(st) {
		t.Error("fortgesetzter Download ist unvollständig")
	}
	files[tree+"images/pxeboot/vmlinuz"] = []byte("anders")
	i, _ = e.s.startCatalog(c, "")
	if i = wait(t, e.s, i.ID); i.Status != "error" || !strings.Contains(i.Error, "Prüfsumme") {
		t.Errorf("falsche Prüfsumme angenommen: %+v", i)
	}
}

// makeISO baut mit genisoimage ein ISO aus leeren oder vorgegebenen Dateien.
func makeISO(t *testing.T, dst string, fill func(root string), names ...string) {
	tool := ""
	for _, n := range []string{"genisoimage", "mkisofs", "xorrisofs"} {
		if p, err := exec.LookPath(n); err == nil {
			tool = p
		}
	}
	if _, err := exec.LookPath("7z"); err != nil || tool == "" {
		t.Skip("genisoimage oder 7z fehlt")
	}
	root := t.TempDir()
	for _, n := range names {
		os.MkdirAll(filepath.Join(root, filepath.Dir(n)), 0o755)
		os.WriteFile(filepath.Join(root, n), []byte(n), 0o644)
	}
	if fill != nil {
		fill(root)
	}
	if out, err := exec.Command(tool, "-quiet", "-J", "-R", "-joliet-long", "-o", dst, root).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
}

func TestPrepareISO(t *testing.T) {
	e := setup(t)
	prep := func(spec Spec, fill func(string), names ...string) *Image {
		i, err := e.s.newImage("Test", "iso", spec)
		if err != nil {
			t.Fatal(err)
		}
		makeISO(t, filepath.Join(e.s.imageDir(i.ID), "image.iso"), fill, names...)
		if err := e.s.prepareISO(context.Background(), i); err != nil {
			t.Fatal(err)
		}
		return i
	}
	exists := func(i *Image, n string) bool {
		_, err := os.Stat(filepath.Join(e.s.imageDir(i.ID), n))
		return err == nil
	}
	win := func(root string) {
		fakeWIM(t, filepath.Join(root, "sources/install.wim"), `<WIM><IMAGE INDEX="1"><NAME>Eval</NAME><WINDOWS><LANGUAGES><DEFAULT>en-US</DEFAULT></LANGUAGES></WINDOWS></IMAGE></WIM>`)
	}
	i := prep(Spec{DropISO: true}, win, "boot/bcd", "boot/boot.sdi", "sources/boot.wim", "sources/setup.exe")
	if i.Kind != "windows" || i.Spec.Lang != "en-US" || len(i.Spec.Editions) != 1 || i.Spec.Disk != "" || exists(i, "image.iso") || !exists(i, "iso/sources/setup.exe") {
		t.Errorf("Windows: %+v", i)
	}
	i = prep(Spec{}, nil, "arch/boot/x86_64/vmlinuz-linux", "arch/boot/x86_64/initramfs-linux.img", "arch/x86_64/airootfs.sfs")
	if i.Kind != "live" || i.Spec.Distro != "arch" || !exists(i, "vmlinuz") || !exists(i, "initrd") || !exists(i, "iso/arch/x86_64/airootfs.sfs") {
		t.Errorf("Arch: %+v", i)
	}
	i = prep(Spec{}, nil, "casper/vmlinuz", "casper/initrd.lz", "EFI/boot/bootx64.efi", "casper/filesystem.squashfs")
	if i.Kind != "live" || !exists(i, "initrd") || !exists(i, "shimx64.efi") || i.Spec.Disk != "image.iso" {
		t.Errorf("Mint: %+v", i)
	}
	i = prep(Spec{}, nil, "casper/vmlinuz", "casper/initrd", "EFI/boot/bootx64.efi", "casper/ubuntu-server-minimal.squashfs")
	if i.Kind != "ubuntu" {
		t.Errorf("Ubuntu Server: %+v", i)
	}
}

func TestAnswerFiles(t *testing.T) {
	e := setup(t)
	img := &Image{ID: 1, Spec: Spec{Distro: "el", Source: `url --url="https://x/"`, Lang: "en-US"}}
	j := &Job{token: "tok", params: Params{Hostname: "pc1", Username: "marcel", Hash: "$6$x$y", Desktop: true, Password: "geheim12", Edition: 2}}
	get := func(kind, file, distro string) string {
		img.Spec.Distro = distro
		b, err := e.s.render(answerFiles[kind][file], e.s.vars(&Machine{Name: "pc1"}, j, img))
		if err != nil {
			t.Fatal(kind, err)
		}
		return string(b)
	}
	must := func(text string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%q fehlt in:\n%s", w, text)
			}
		}
	}
	must(get("kickstart", "ks.cfg", "el"), `url --url="https://x/"`, "ignoredisk --only-use=$D", "@^graphical-server-environment", "eula --agreed")
	if ks := get("kickstart", "ks.cfg", "fedora"); strings.Contains(ks, "eula") || !strings.Contains(ks, "@^workstation-product-environment") {
		t.Error(ks)
	}
	must(get("debian", "preseed.cfg", "kali"), "http.kali.org", "kali-linux-default kali-desktop-xfce", "systemctl enable ssh NetworkManager; echo pc1 > /target/etc/hostname")
	must(get("debian", "preseed.cfg", ""), "deb.debian.org", "gnome-desktop")
	must(get("ubuntu", "user-data", ""), "  packages: [ubuntu-desktop-minimal]\n  updates")
	must(get("windows", "unattend.xml", ""), "<UILanguage>en-US</UILanguage>", "<InputLocale>de-DE</InputLocale>")
	if strings.Contains(get("windows", "unattend.xml", ""), "AdministratorPassword") {
		t.Error("Administratorkennwort nur unter Windows Server")
	}
	img.Spec.Editions = []Edition{{1, "Windows Server 2022 Standard", false}}
	must(get("windows", "unattend.xml", ""), "<AdministratorPassword><Value>geheim12</Value>")
	must(get("windows", "install.bat", ""), `Z:\sources\setup.exe`)
}

// TestCatalogOnline prüft die echten Adressen. Läuft nur mit PXEKVM_ONLINE=1.
func TestCatalogOnline(t *testing.T) {
	if os.Getenv("PXEKVM_ONLINE") == "" {
		t.Skip("PXEKVM_ONLINE ist nicht gesetzt")
	}
	ctx := context.Background()
	head := func(t *testing.T, u string) {
		t.Helper()
		req, _ := http.NewRequest("GET", u, nil)
		r, err := fetchClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Error(u, r.Status)
		}
		t.Logf("%s, %d MB", r.Request.URL, r.ContentLength>>20)
	}
	for _, c := range catalog {
		t.Run(c.Key, func(t *testing.T) {
			var tree string
			switch {
			case c.Group == "windows":
				for _, l := range []string{"de", "en"} {
					u, n, err := checkWindowsLink(ctx, windowsLink(c, l), l)
					t.Logf("%s, %d MB", u, n>>20)
					if err != nil {
						t.Error(err)
					}
				}
			case c.Kind == "debian":
				sums, err := fetchText(ctx, c.base+"/SHA256SUMS")
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range []string{"linux", "initrd.gz", "bootnetx64.efi"} {
					if s, _ := sumFor(sums, exact("netboot/debian-installer/amd64/"+f)); s == "" {
						t.Error(f, "fehlt in der Prüfsummenliste")
						continue
					}
					head(t, c.base+"/netboot/debian-installer/amd64/"+f)
				}
			case c.Key == "fedora", c.Key == "mint":
				h, err := fetchText(ctx, c.base+"/")
				if err != nil {
					t.Fatal(err)
				}
				t.Log(versions(h))
				if c.Key == "fedora" {
					tree = c.base + "/" + versions(h)[0] + "/Server/x86_64/os"
				} else {
					b := c.base + "/" + versions(h)[0]
					sums, err := fetchText(ctx, b+"/sha256sum.txt")
					t.Log(sums, err)
				}
			case c.Kind == "kickstart":
				tree = c.base + "/BaseOS/x86_64/os"
				head(t, c.base+"/AppStream/x86_64/os/repodata/repomd.xml")
			default:
				n := map[string]string{"ubuntu": "SHA256SUMS", "live": "sha256sums.txt"}[c.Kind]
				sums, err := fetchText(ctx, c.base+"/"+n)
				t.Log(sums, err)
			}
			if tree != "" {
				info, err := fetchText(ctx, tree+"/.treeinfo")
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range []string{"images/pxeboot/vmlinuz", "images/pxeboot/initrd.img", "images/install.img"} {
					if treeSums(info)[f] == "" {
						t.Error("Prüfsumme fehlt:", f)
					}
					head(t, tree+"/"+f)
				}
				head(t, tree+"/EFI/BOOT/BOOTX64.EFI")
			}
		})
	}
}
