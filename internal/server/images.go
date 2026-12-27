package server

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/proto"
)

// Spec sind die Einzelheiten eines Images.
type Spec struct {
	Disk    string `json:"disk,omitempty"` // Datei, die sich als USB-Laufwerk einlegen lässt
	Cmdline string `json:"cmdline,omitempty"`
	Answer  string `json:"answer,omitempty"`
	BCD     string `json:"bcd,omitempty"`
	SDI     string `json:"sdi,omitempty"`
	WIM     string `json:"wim,omitempty"`
	URL     string `json:"url,omitempty"`

	Key      string    `json:"key,omitempty"`      // Vorlage, aus der es stammt
	Distro   string    `json:"distro,omitempty"`   // kali, fedora, el, mint, arch
	Source   string    `json:"source,omitempty"`   // Paketquellen für Kickstart
	Editions []Edition `json:"editions,omitempty"` // Ausgaben in einem Windows-Image
	Lang     string    `json:"lang,omitempty"`     // Sprache eines Windows-Images
	DropISO  bool      `json:"dropIso,omitempty"`  // ISO nach dem Entpacken löschen
}

type Image struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`   // debian, ubuntu, kickstart, cachyos, windows, live, linux, iso
	Status   string  `json:"status"` // loading, preparing, ready, error
	Error    string  `json:"error"`
	Size     int64   `json:"size"`
	SHA256   string  `json:"sha256"`
	Spec     Spec    `json:"spec"`
	Created  int64   `json:"created"`
	Progress float64 `json:"progress"`
	Netboot  bool    `json:"netboot"`
}

func (i *Image) netboot() bool { return ipxeScripts[i.Kind] != "" }

const imageCols = `id,name,kind,status,error,size,sha256,spec,created`

var progress sync.Map // Image-ID → Anteil 0..1

func scanImage(r scanner) (*Image, error) {
	i := &Image{}
	var sp string
	if err := r.Scan(&i.ID, &i.Name, &i.Kind, &i.Status, &i.Error, &i.Size, &i.SHA256, &sp, &i.Created); err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(sp), &i.Spec)
	i.Netboot = i.netboot()
	if p, ok := progress.Load(i.ID); ok {
		i.Progress = p.(float64)
	}
	return i, nil
}

func (s *Server) image(id int64) (*Image, error) {
	return scanImage(s.db.QueryRow(`SELECT `+imageCols+` FROM images WHERE id=?`, id))
}

func (s *Server) imageDir(id int64) string {
	return filepath.Join(s.cfg.DataDir, "images", fmt.Sprint(id))
}

func (s *Server) mountMsg(i *Image, cdrom bool) proto.Mount {
	return proto.Mount{Path: fmt.Sprintf("/agent/images/%d", i.ID), Name: i.Name, Size: i.Size, SHA256: i.SHA256, CDROM: cdrom}
}

func (s *Server) saveImage(i *Image) error {
	sp, _ := json.Marshal(i.Spec)
	_, err := s.db.Exec(`UPDATE images SET kind=?,status=?,error=?,size=?,sha256=?,spec=? WHERE id=?`, i.Kind, i.Status, i.Error, i.Size, i.SHA256, string(sp), i.ID)
	s.events.publish("images")
	return err
}

func (s *Server) newImage(name, kind string, spec Spec) (*Image, error) {
	name = clip(strings.TrimSpace(name))
	if name == "" {
		return nil, bad("Bitte einen Namen angeben")
	}
	sp, _ := json.Marshal(spec)
	res, err := s.db.Exec(`INSERT INTO images(name,kind,status,spec,created) VALUES(?,?,'loading',?,?)`, name, kind, string(sp), now())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if err := os.MkdirAll(s.imageDir(id), 0o755); err != nil {
		return nil, err
	}
	s.events.publish("images")
	return s.image(id)
}

func (s *Server) failImage(i *Image, err error) {
	progress.Delete(i.ID)
	i.Status, i.Error = "error", err.Error()
	s.saveImage(i)
}

// store schreibt einen Datenstrom in den Image-Ordner und bildet die Prüfsumme.
func (s *Server) store(i *Image, name string, r io.Reader, size int64) (int64, string, error) {
	p := filepath.Join(s.imageDir(i.ID), name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return 0, "", err
	}
	f, err := os.Create(p + ".part")
	if err != nil {
		return 0, "", err
	}
	defer os.Remove(p + ".part")
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var n int64
	last := time.Now()
	for {
		k, err := r.Read(buf)
		if k > 0 {
			if _, werr := f.Write(buf[:k]); werr != nil {
				return n, "", fmt.Errorf("Schreiben fehlgeschlagen: %w", werr)
			}
			h.Write(buf[:k])
			n += int64(k)
			if size > 0 && time.Since(last) > time.Second {
				last = time.Now()
				progress.Store(i.ID, float64(n)/float64(size))
				s.events.publish("images")
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, "", err
		}
	}
	if size > 0 && n != size {
		return n, "", errors.New("Übertragung unvollständig")
	}
	if err := f.Sync(); err != nil {
		return n, "", err
	}
	os.Chmod(p+".part", 0o644)
	return n, hex.EncodeToString(h.Sum(nil)), os.Rename(p+".part", p)
}

var fetchClient = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second}}

// resumeBody setzt einen abgebrochenen Download an derselben Stelle fort.
type resumeBody struct {
	ctx   context.Context
	url   string
	etag  string
	body  io.ReadCloser
	n     int64
	size  int64
	tries int
}

func (b *resumeBody) Read(p []byte) (int, error) {
	for {
		k, err := b.body.Read(p)
		b.n += int64(k)
		if err == nil || k > 0 {
			return k, nil
		}
		if b.size <= 0 || b.n >= b.size {
			return 0, err
		}
		if b.tries >= 20 || b.ctx.Err() != nil {
			return 0, errors.Join(errors.New("Verbindung abgebrochen"), b.ctx.Err())
		}
		b.tries++
		select {
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		case <-time.After(retryWait):
		}
		req, err := http.NewRequestWithContext(b.ctx, "GET", b.url, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", b.n))
		if b.etag != "" {
			req.Header.Set("If-Range", b.etag)
		}
		resp, err := fetchClient.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			if resp.StatusCode >= 500 {
				continue
			}
			return 0, errors.New("Verbindung abgebrochen, der Server kann den Download nicht fortsetzen")
		}
		b.body.Close()
		b.body = resp.Body
	}
}

var retryWait = 3 * time.Second

func (s *Server) fetch(ctx context.Context, i *Image, u, name, want string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := fetchClient.Do(req)
	if err != nil {
		return 0, err
	}
	b := &resumeBody{ctx: ctx, url: resp.Request.URL.String(), etag: resp.Header.Get("ETag"), body: resp.Body, size: resp.ContentLength}
	if strings.HasPrefix(b.etag, "W/") {
		b.etag = ""
	}
	defer func() { b.body.Close() }()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("%s: %s", u, resp.Status)
	}
	if free := freeSpace(s.cfg.DataDir); free > 0 && resp.ContentLength > free {
		return 0, errors.New("Auf dem Server ist nicht genug Speicherplatz frei")
	}
	n, sum, err := s.store(i, name, b, resp.ContentLength)
	if err != nil {
		return n, err
	}
	if want != "" && !strings.EqualFold(sum, want) {
		os.Remove(filepath.Join(s.imageDir(i.ID), name))
		return n, fmt.Errorf("Prüfsumme von %s stimmt nicht", name)
	}
	i.SHA256 = sum
	return n, nil
}

func fetchText(ctx context.Context, u string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	resp, err := fetchClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

func sumFor(list string, re *regexp.Regexp) (sum, file string) {
	sc := bufio.NewScanner(strings.NewReader(list))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 {
			n := strings.TrimPrefix(strings.TrimPrefix(f[1], "*"), "./")
			if re.MatchString(n) {
				sum, file = f[0], n // die letzte passende Zeile ist die neueste Version
			}
		}
	}
	return
}

// findPath sucht einen Pfad unabhängig von Groß- und Kleinschreibung.
func findPath(root, rel string) string {
	cur, out := root, ""
	for _, part := range strings.Split(rel, "/") {
		es, _ := os.ReadDir(cur)
		hit := ""
		for _, e := range es {
			if strings.EqualFold(e.Name(), part) {
				hit = e.Name()
			}
		}
		if hit == "" {
			return ""
		}
		cur, out = filepath.Join(cur, hit), strings.TrimPrefix(out+"/"+hit, "/")
	}
	return out
}

// prepareISO erkennt den Inhalt und holt heraus, was der Netzwerk-Boot braucht.
func (s *Server) prepareISO(ctx context.Context, i *Image) error {
	i.Status, i.Spec.Disk = "preparing", "image.iso"
	s.saveImage(i)
	dir := s.imageDir(i.ID)
	iso := filepath.Join(dir, "image.iso")
	out, err := exec.CommandContext(ctx, "7z", "l", "-ba", iso).Output()
	if err != nil {
		return errors.New("Die Datei ist kein lesbares ISO-Image")
	}
	list := strings.ToLower(strings.ReplaceAll(string(out), `\`, "/"))
	has := func(p string) bool { return strings.Contains(list, p) }
	extract := func(to string, files ...string) error {
		b, err := exec.CommandContext(ctx, "7z", append([]string{"x", "-y", "-bd", "-o" + to, iso}, files...)...).CombinedOutput()
		if err != nil {
			t := strings.TrimSpace(string(b))
			return fmt.Errorf("Entpacken fehlgeschlagen: %s", t[max(0, len(t)-200):])
		}
		return nil
	}
	i.Kind = "iso"
	switch {
	case has("sources/boot.wim") && (has("sources/install.wim") || has("sources/install.esd") || has("sources/install.swm")):
		to := filepath.Join(dir, "iso")
		if err := extract(to); err != nil {
			return err
		}
		i.Spec.BCD, i.Spec.SDI, i.Spec.WIM = findPath(to, "boot/bcd"), findPath(to, "boot/boot.sdi"), findPath(to, "sources/boot.wim")
		if i.Spec.BCD == "" || i.Spec.SDI == "" || i.Spec.WIM == "" {
			return errors.New("Im Windows-Image fehlen Boot-Dateien")
		}
		exec.Command("chmod", "-R", "u=rwX,go=rX", to).Run()
		i.Kind = "windows"
		s.readWindows(i, to)
		if i.Spec.DropISO { // sonst läge alles doppelt auf der Platte
			if err := os.Remove(iso); err != nil {
				return err
			}
			i.Spec.Disk = ""
		}
	case has("arch/boot/x86_64/vmlinuz-linux-cachyos-lts") && has("arch/x86_64/airootfs"):
		if err := archFiles(dir, extract, "vmlinuz-linux-cachyos-lts", "initramfs-linux-cachyos-lts.img"); err != nil {
			return err
		}
		i.Kind, i.Spec.Distro = "cachyos", "arch"
	case has("arch/boot/x86_64/vmlinuz-linux") && has("arch/x86_64/airootfs"):
		if err := archFiles(dir, extract, "vmlinuz-linux", "initramfs-linux.img"); err != nil {
			return err
		}
		i.Kind, i.Spec.Distro = "live", "arch"
	case has("casper/vmlinuz") && has("casper/initrd"):
		tmp := filepath.Join(dir, "tmp")
		defer os.RemoveAll(tmp)
		if err := extract(tmp, "casper/vmlinuz", "casper/initrd*", "EFI/boot/bootx64.efi"); err != nil {
			return err
		}
		for _, f := range [][]string{{"vmlinuz", "casper/vmlinuz"}, {"initrd", "casper/initrd", "casper/initrd.lz", "casper/initrd.gz"}, {"shimx64.efi", "efi/boot/bootx64.efi"}} {
			p := ""
			for _, src := range f[1:] {
				if p == "" {
					p = findPath(tmp, src)
				}
			}
			if p == "" {
				return fmt.Errorf("%s fehlt im Image", f[1])
			}
			if err := os.Rename(filepath.Join(tmp, p), filepath.Join(dir, f[0])); err != nil {
				return err
			}
			os.Chmod(filepath.Join(dir, f[0]), 0o644)
		}
		// Der Ubuntu-Server-Installer liest eine Antwortdatei, Desktop-Images starten als Live-System.
		i.Kind, i.Spec.Distro = "live", "casper"
		if has("ubuntu-server") {
			i.Kind, i.Spec.Distro = "ubuntu", ""
		}
	}
	i.Status = "ready"
	return s.saveImage(i)
}

func (s *Server) background(i *Image, f func(ctx context.Context) error) {
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 6*time.Hour)
		defer cancel()
		if err := f(ctx); err != nil {
			s.failImage(i, err)
		}
		progress.Delete(i.ID)
		s.events.publish("images")
	}()
}

func httpURL(v string) error {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return bad("Bitte eine vollständige Adresse mit http:// oder https:// angeben")
	}
	return nil
}

func (s *Server) images() ([]*Image, error) {
	rows, err := s.db.Query(`SELECT ` + imageCols + ` FROM images ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Image{}
	for rows.Next() {
		i, err := scanImage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Server) imageRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/images", s.user(func(w http.ResponseWriter, r *http.Request) (any, error) {
		out, err := s.images()
		if err != nil {
			return nil, err
		}
		return map[string]any{"images": out, "catalog": catalog, "free": freeSpace(s.cfg.DataDir)}, nil
	}))
	m.HandleFunc("POST /api/images/catalog", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Key, Lang string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if c := findCatalog(in.Key); c != nil {
			i, err := s.startCatalog(*c, in.Lang)
			if err != nil {
				return nil, err
			}
			s.log(r, "Image wird geladen", i.Name)
			return i, nil
		}
		return nil, bad("Unbekanntes Image")
	}))
	m.HandleFunc("POST /api/images/url", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Name, URL, SHA256 string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if err := httpURL(in.URL); err != nil {
			return nil, err
		}
		i, err := s.newImage(in.Name, "iso", Spec{URL: in.URL})
		if err != nil {
			return nil, err
		}
		s.log(r, "Image wird geladen: "+in.URL, in.Name)
		s.background(i, func(ctx context.Context) error {
			var err error
			if i.Size, err = s.fetch(ctx, i, in.URL, "image.iso", strings.TrimSpace(in.SHA256)); err != nil {
				return err
			}
			return s.prepareISO(ctx, i)
		})
		return i, nil
	}))
	m.HandleFunc("POST /api/images/linux", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Name, Kernel, Initrd, Cmdline, Answer string }
		if err := readJSON(r, &in); err != nil {
			return nil, err
		}
		if httpURL(in.Kernel) != nil || httpURL(in.Initrd) != nil {
			return nil, bad("Kernel und Initrd brauchen eine vollständige Adresse")
		}
		if strings.ContainsAny(in.Cmdline, "\r\n") {
			return nil, bad("Die Kernel-Parameter müssen in einer Zeile stehen")
		}
		sample := bootVars{}
		if _, err := s.render(in.Cmdline+in.Answer, sample); err != nil {
			return nil, bad("Vorlage fehlerhaft: " + err.Error())
		}
		i, err := s.newImage(in.Name, "linux", Spec{Cmdline: in.Cmdline, Answer: in.Answer})
		if err != nil {
			return nil, err
		}
		s.log(r, "Eigenes Linux-Image angelegt", in.Name)
		s.background(i, func(ctx context.Context) error {
			a, err := s.fetch(ctx, i, in.Kernel, "kernel", "")
			if err != nil {
				return err
			}
			b, err := s.fetch(ctx, i, in.Initrd, "initrd", "")
			if err != nil {
				return err
			}
			i.Size, i.SHA256, i.Status = a+b, "", "ready"
			return s.saveImage(i)
		})
		return i, nil
	}))
	m.HandleFunc("PUT /api/images/upload", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if r.ContentLength <= 0 {
			return nil, bad("Die Datei ist leer")
		}
		if free := freeSpace(s.cfg.DataDir); free > 0 && r.ContentLength > free {
			return nil, bad("Auf dem Server ist nicht genug Speicherplatz frei")
		}
		i, err := s.newImage(r.URL.Query().Get("name"), "iso", Spec{})
		if err != nil {
			return nil, err
		}
		n, sum, err := s.store(i, "image.iso", r.Body, r.ContentLength)
		if err != nil {
			s.db.Exec(`DELETE FROM images WHERE id=?`, i.ID)
			os.RemoveAll(s.imageDir(i.ID))
			progress.Delete(i.ID)
			s.events.publish("images")
			return nil, bad("Upload abgebrochen: " + err.Error())
		}
		i.Size, i.SHA256 = n, sum
		s.log(r, "Image hochgeladen", i.Name)
		s.background(i, func(ctx context.Context) error { return s.prepareISO(ctx, i) })
		return i, nil
	}))
	m.HandleFunc("DELETE /api/images/{id}", s.admin(func(w http.ResponseWriter, r *http.Request) (any, error) {
		i, err := s.image(pathID(r))
		if err != nil {
			return nil, err
		}
		if i.Status == "loading" || i.Status == "preparing" {
			return nil, bad("Das Image wird noch geladen")
		}
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE image_id=? AND `+activeJob, i.ID).Scan(&n)
		if n > 0 {
			return nil, bad("Mit diesem Image läuft gerade eine Installation")
		}
		if _, err := s.db.Exec(`DELETE FROM images WHERE id=?`, i.ID); err != nil {
			return nil, err
		}
		s.log(r, "Image gelöscht", i.Name)
		s.events.publish("images")
		return nil, os.RemoveAll(s.imageDir(i.ID))
	}))
}

// archFiles holt Kernel, Initrd und Live-System aus einem ISO nach Art von Arch Linux.
func archFiles(dir string, extract func(string, ...string) error, kernel, initrd string) error {
	to := filepath.Join(dir, "iso")
	if err := extract(to, "arch/boot/x86_64", "arch/x86_64"); err != nil {
		return err
	}
	exec.Command("chmod", "-R", "u=rwX,go=rX", to).Run()
	for src, dst := range map[string]string{kernel: "vmlinuz", initrd: "initrd"} {
		if err := os.Rename(filepath.Join(to, "arch/boot/x86_64", src), filepath.Join(dir, dst)); err != nil {
			return err
		}
	}
	return nil
}
