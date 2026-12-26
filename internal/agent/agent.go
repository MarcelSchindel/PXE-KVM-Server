// Package agent ist die Firmware der KVM-Box: Bild, Eingaben, Laufwerk und Power.
package agent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/MarcelSchindel/PXE-KVM-Server/internal/proto"
	"github.com/coder/websocket"
)

type power interface {
	State() string
	Do(string) error
}

type Agent struct {
	cfg     *Config
	version string
	client  *http.Client
	sim     *Sim
	gadget  *Gadget
	power   power
	input   *Input
	rtc     *RTC
	cap     *Capture

	mu       sync.Mutex
	media    string
	loading  float64
	setupErr string
	mediaMu  sync.Mutex
	keysMu   sync.Mutex
}

type nullSink struct{}

func (nullSink) Keyboard([8]byte)                    {}
func (nullSink) AbsMouse(byte, uint16, uint16, int8) {}
func (nullSink) RelMouse(byte, int8, int8, int8)     {}

func New(cfg *Config, version string) (*Agent, error) {
	a := &Agent{cfg: cfg, version: version}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "media"), 0o755); err != nil {
		return nil, err
	}
	var sink Sink = nullSink{}
	if cfg.Source == "sim" {
		a.sim = NewSim()
		a.power, sink = a.sim, a.sim
	}
	if cfg.Gadget {
		g := NewGadget()
		if err := g.Setup(); err != nil {
			slog.Error("USB", "err", err)
			a.setupErr = err.Error()
		} else {
			a.gadget, sink = g, g
		}
	}
	if cfg.GPIOChip != "" {
		atx, err := NewATX(cfg)
		if err != nil {
			slog.Error("Power-Steuerung", "err", err)
			a.setupErr = "Power-Steuerung: " + err.Error()
		} else {
			a.power = atx
		}
	}
	a.input = NewInput(sink)
	var err error
	if a.rtc, err = NewRTC(cfg.UDPPort, a.input); err != nil {
		return nil, err
	}
	a.cap = NewCapture(cfg, a.sim, a.rtc.WriteRTP)
	a.rtc.viewers = a.cap.Viewers
	a.client = &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(cfg.Fingerprint), ForceAttemptHTTP2: false}}
	return a, nil
}

// tlsConfig vertraut genau dem hinterlegten Serverzertifikat. Ohne Fingerabdruck
// gilt die normale Prüfung über die Zertifizierungsstellen des Systems.
func tlsConfig(fp string) *tls.Config {
	fp = strings.ToLower(strings.ReplaceAll(fp, ":", ""))
	if fp == "" {
		return &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("kein Zertifikat")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if hex.EncodeToString(sum[:]) != fp {
				return errors.New("Serverzertifikat passt nicht zum hinterlegten Fingerabdruck")
			}
			return nil
		}}
}

func (a *Agent) Run(ctx context.Context) error {
	go a.cap.Run(ctx)
	wait := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			break
		}
		slog.Warn("Verbindung zum Server getrennt", "err", err)
		if time.Since(start) > 30*time.Second {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 20*time.Second)
	}
	a.input.ReleaseAll()
	return nil
}

// Close gibt den Videoport frei.
func (a *Agent) Close() {
	a.rtc.CloseAll()
	if a.rtc.conn != nil {
		a.rtc.conn.Close()
	}
}

func (a *Agent) session(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	c, resp, err := websocket.Dial(dctx, "wss"+strings.TrimPrefix(a.cfg.Server, "https")+"/agent/ws", &websocket.DialOptions{
		HTTPClient: a.client, HTTPHeader: http.Header{"Authorization": {"Bearer " + a.cfg.Token}}})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			a.rtc.CloseAll()
			return errors.New("Zugang abgelehnt, Token prüfen")
		}
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	slog.Info("Mit Server verbunden", "server", a.cfg.Server)
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		var last string
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		var sent time.Time
		for {
			st, _ := json.Marshal(a.status())
			if string(st) != last || time.Since(sent) > 15*time.Second {
				if a.send(ctx, c, proto.Msg{Type: proto.TypeStatus, Data: st}) != nil {
					return
				}
				last, sent = string(st), time.Now()
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return err
		}
		var m proto.Msg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		go func() {
			res, err := a.handle(ctx, m)
			r := proto.Msg{ID: m.ID, Type: proto.TypeReply}
			if err != nil {
				r.Error = err.Error()
			} else if res != nil {
				r.Data, _ = json.Marshal(res)
			}
			a.send(ctx, c, r)
		}()
	}
}

func (a *Agent) send(ctx context.Context, c *websocket.Conn, m proto.Msg) error {
	b, _ := json.Marshal(m)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, b)
}

func (a *Agent) status() proto.Status {
	sig, capErr := a.cap.State()
	s := proto.Status{Version: a.version, Signal: sig.OK, Width: sig.Width, Height: sig.Height, FPS: sig.FPS,
		Encoder: a.cfg.Encoder, Power: "unknown", Viewers: a.cap.Viewers(0), Simulated: a.sim != nil}
	if a.power != nil {
		s.Power, s.HasATX = a.power.State(), true
	}
	if a.sim != nil {
		s.USB = s.Power == "on"
	} else if a.gadget != nil {
		s.USB = a.gadget.Connected()
	}
	a.mu.Lock()
	s.Media, s.MediaLoad, s.Error = a.media, a.loading, a.setupErr
	a.mu.Unlock()
	if s.Error == "" {
		s.Error = capErr
	}
	return s
}

func decode[T any](m proto.Msg) (T, error) {
	var v T
	err := json.Unmarshal(m.Data, &v)
	return v, err
}

func (a *Agent) handle(ctx context.Context, m proto.Msg) (any, error) {
	switch m.Type {
	case proto.TypeOffer:
		o, err := decode[proto.Offer](m)
		if err != nil {
			return nil, err
		}
		sdp, err := a.rtc.Accept(o.SDP, o.ReadOnly)
		return proto.Answer{SDP: sdp}, err
	case proto.TypePower:
		p, err := decode[proto.Power](m)
		if err != nil {
			return nil, err
		}
		if a.power == nil {
			return nil, errors.New("an dieser Box ist keine Power-Steuerung angeschlossen")
		}
		return nil, a.power.Do(p.Action)
	case proto.TypeKeys:
		k, err := decode[proto.Keys](m)
		if err != nil {
			return nil, err
		}
		return nil, a.typeKeys(ctx, k)
	case proto.TypeMount:
		v, err := decode[proto.Mount](m)
		if err != nil {
			return nil, err
		}
		return nil, a.mount(ctx, v)
	case proto.TypeDisconnect:
		a.rtc.CloseAll()
		return nil, nil
	case proto.TypeEject:
		return nil, a.eject()
	}
	return nil, fmt.Errorf("unbekannte Anfrage %q", m.Type)
}

func (a *Agent) typeKeys(ctx context.Context, k proto.Keys) error {
	a.keysMu.Lock()
	defer a.keysMu.Unlock()
	sleep := func(ms int) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(ms) * time.Millisecond):
			return nil
		}
	}
	for _, s := range k.Steps {
		for i := 0; i < max(1, min(s.Repeat, 300)); i++ {
			for _, u := range s.Keys {
				a.input.Key(u, true)
			}
			err := sleep(30)
			for _, u := range s.Keys {
				a.input.Key(u, false)
			}
			if err != nil {
				return err
			}
			if err := sleep(max(10, s.IntervalMS)); err != nil {
				return err
			}
		}
		if err := sleep(s.AfterMS); err != nil {
			return err
		}
	}
	return nil
}

var reSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

// mount lädt das Image einmalig auf die Box und legt es dann ein.
func (a *Agent) mount(ctx context.Context, m proto.Mount) error {
	a.mediaMu.Lock()
	defer a.mediaMu.Unlock()
	if !reSHA.MatchString(m.SHA256) || !strings.HasPrefix(m.Path, "/") {
		return errors.New("ungültige Image-Angaben")
	}
	if a.gadget == nil && a.sim == nil {
		return errors.New("USB-Verbindung ist nicht eingerichtet")
	}
	file := filepath.Join(a.cfg.DataDir, "media", m.SHA256+".img")
	if st, err := os.Stat(file); err != nil || st.Size() != m.Size {
		if err := a.insert("", "", false); err != nil {
			return err
		}
		a.dropCache(file)
		if err := a.download(ctx, m, file); err != nil {
			a.setLoad(0)
			return fmt.Errorf("Image laden: %w", err)
		}
	}
	a.setLoad(0)
	return a.insert(file, m.Name, m.CDROM)
}

func (a *Agent) insert(file, name string, cdrom bool) error {
	if a.gadget != nil {
		if err := a.gadget.SetMedia(file, cdrom); err != nil {
			return err
		}
	}
	if a.sim != nil {
		a.sim.SetMedia(name)
	}
	a.mu.Lock()
	a.media = name
	a.mu.Unlock()
	return nil
}

func (a *Agent) eject() error {
	a.mediaMu.Lock()
	defer a.mediaMu.Unlock()
	return a.insert("", "", false)
}

func (a *Agent) setLoad(f float64) { a.mu.Lock(); a.loading = f; a.mu.Unlock() }

// dropCache behält nur das aktuelle Image, der Speicher der Box ist klein.
func (a *Agent) dropCache(keep string) {
	es, _ := filepath.Glob(filepath.Join(a.cfg.DataDir, "media", "*"))
	for _, e := range es {
		if e != keep {
			os.Remove(e)
		}
	}
}

func (a *Agent) download(ctx context.Context, m proto.Mount, file string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", a.cfg.Server+m.Path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Server antwortet mit %s", resp.Status)
	}
	f, err := os.Create(file + ".part")
	if err != nil {
		return err
	}
	defer os.Remove(file + ".part")
	defer f.Close()
	h := sha256.New()
	var n int64
	buf := make([]byte, 1<<20)
	for {
		k, err := resp.Body.Read(buf)
		if k > 0 {
			if _, err := f.Write(buf[:k]); err != nil {
				return err
			}
			h.Write(buf[:k])
			n += int64(k)
			a.setLoad(float64(int(float64(n)/float64(max(1, m.Size))*100)) / 100)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return errors.New("Prüfsumme stimmt nicht")
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return os.Rename(file+".part", file)
}
