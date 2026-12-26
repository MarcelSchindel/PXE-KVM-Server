package agent

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// Signal beschreibt, was gerade am HDMI-Eingang ankommt.
type Signal struct {
	OK            bool
	Width, Height int
	FPS           int
}

// Capture startet bei Bedarf den Encoder und gibt dessen RTP-Pakete weiter.
// Der Encoder schickt RTP direkt an einen lokalen Port. So endet ein Bild mit
// dem Marker-Bit und niemand muss auf den Beginn des nächsten Bildes warten.
type Capture struct {
	cfg  *Config
	sim  *Sim
	out  func(*rtp.Packet)
	kick chan struct{}

	mu      sync.Mutex
	viewers int
	idle    time.Time
	signal  Signal
	lastErr string
}

func NewCapture(cfg *Config, sim *Sim, out func(*rtp.Packet)) *Capture {
	return &Capture{cfg: cfg, sim: sim, out: out, kick: make(chan struct{}, 1)}
}

// linger hält den Encoder nach dem letzten Betrachter noch warm.
const linger = 20 * time.Second

func (c *Capture) Viewers(d int) int {
	c.mu.Lock()
	c.viewers += d
	c.idle = time.Now()
	n := c.viewers
	c.mu.Unlock()
	if d > 0 {
		select {
		case c.kick <- struct{}{}:
		default:
		}
	}
	return n
}

func (c *Capture) State() (Signal, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signal, c.lastErr
}

func (c *Capture) wanted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewers > 0 || time.Since(c.idle) < linger
}

func (c *Capture) set(s Signal, err string) {
	c.mu.Lock()
	c.signal, c.lastErr = s, err
	c.mu.Unlock()
}

// Run überwacht das Signal und startet den Encoder neu, wenn sich die Auflösung ändert.
func (c *Capture) Run(ctx context.Context) {
	if c.sim == nil {
		if err := applyEDID(c.cfg); err != nil {
			slog.Warn("EDID", "err", err)
		}
	}
	for ctx.Err() == nil {
		s, err := c.probe()
		if err != nil {
			c.set(Signal{}, err.Error())
		} else {
			c.set(s, "")
		}
		if s.OK && c.wanted() {
			started := time.Now()
			if err := c.encode(ctx, s); err != nil && ctx.Err() == nil {
				slog.Warn("Encoder beendet", "err", err)
				if sig, _ := c.State(); sig.OK {
					c.set(sig, err.Error())
				}
			}
			if time.Since(started) > 3*time.Second {
				continue
			}
		}
		select {
		case <-ctx.Done():
		case <-c.kick:
		case <-time.After(time.Second):
		}
	}
}

var (
	reWidth  = regexp.MustCompile(`Active width:\s*(\d+)`)
	reHeight = regexp.MustCompile(`Active height:\s*(\d+)`)
	reFPS    = regexp.MustCompile(`\(([\d.]+) frames per second\)`)
)

func parseTimings(out string) Signal {
	num := func(re *regexp.Regexp) float64 {
		if m := re.FindStringSubmatch(out); m != nil {
			f, _ := strconv.ParseFloat(m[1], 64)
			return f
		}
		return 0
	}
	s := Signal{Width: int(num(reWidth)), Height: int(num(reHeight)), FPS: int(num(reFPS) + 0.5)}
	s.OK = s.Width > 0 && s.Height > 0
	return s
}

func (c *Capture) probe() (Signal, error) {
	if c.sim != nil {
		return Signal{OK: c.sim.State() == "on", Width: simW, Height: simH, FPS: c.fps(60)}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "v4l2-ctl", "-d", c.cfg.Source, "--query-dv-timings").CombinedOutput()
	if s := parseTimings(string(out)); s.OK {
		if s.FPS == 0 {
			s.FPS = 60
		}
		return s, nil
	}
	if err == nil || strings.Contains(string(out), "VIDIOC_QUERY_DV_TIMINGS") {
		if strings.Contains(string(out), "Inappropriate ioctl") || strings.Contains(string(out), "ENOTTY") {
			// USB-Grabber und Testtreiber kennen keine Timings, dort ist das Format fest.
			return Signal{OK: true, Width: 1920, Height: 1080, FPS: c.fps(30)}, nil
		}
		return Signal{}, nil // kein Signal
	}
	return Signal{}, fmt.Errorf("Videoeingang %s: %s", c.cfg.Source, strings.TrimSpace(string(out)))
}

func (c *Capture) fps(sig int) int {
	if c.cfg.FPS > 0 && c.cfg.FPS < sig {
		return c.cfg.FPS
	}
	return sig
}

// command baut den Encoder-Aufruf. Allen gemeinsam: keine B-Bilder, kleiner
// Puffer, jede Sekunde ein Vollbild für neue Betrachter und nach Paketverlust.
func (c *Capture) command(s Signal, port int) []string {
	fps := c.fps(s.FPS)
	br := c.cfg.Bitrate
	size := fmt.Sprintf("%dx%d", s.Width, s.Height)
	rtpOut := []string{"-an", "-f", "rtp", "-payload_type", "96", fmt.Sprintf("rtp://127.0.0.1:%d?pkt_size=1200", port)}
	base := []string{"ffmpeg", "-hide_banner", "-loglevel", "error", "-nostats", "-fflags", "nobuffer", "-flags", "low_delay"}
	in := []string{"-f", "v4l2", "-thread_queue_size", "2", "-framerate", fmt.Sprint(s.FPS), "-video_size", size, "-i", c.cfg.Source}
	if c.sim != nil {
		in = []string{"-probesize", "32", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", size, "-r", fmt.Sprint(fps), "-i", "pipe:0"}
	}
	rate := []string{"-g", fmt.Sprint(fps), "-bf", "0", "-b:v", fmt.Sprintf("%dk", br)}
	if c.sim == nil && fps < s.FPS {
		rate = append(rate, "-r", fmt.Sprint(fps))
	}
	enc := c.cfg.Encoder
	if c.sim != nil {
		enc = "x264"
	}
	switch enc {
	case "custom":
		cmd := strings.NewReplacer("{device}", c.cfg.Source, "{width}", fmt.Sprint(s.Width), "{height}", fmt.Sprint(s.Height),
			"{fps}", fmt.Sprint(fps), "{bitrate}", fmt.Sprint(br), "{port}", fmt.Sprint(port)).Replace(c.cfg.Command)
		return []string{"sh", "-c", "exec " + cmd}
	case "rockchip":
		// ffmpeg liest die mehrteiligen Puffer des RK3588-Eingangs nicht, GStreamer schon.
		return []string{"gst-launch-1.0", "-q",
			"v4l2src", "device=" + c.cfg.Source, "io-mode=4", "!",
			fmt.Sprintf("video/x-raw,width=%d,height=%d", s.Width, s.Height), "!",
			"queue", "max-size-buffers=1", "leaky=downstream", "!",
			"mpph264enc", "rc-mode=cbr", fmt.Sprintf("bps=%d", br*1000), fmt.Sprintf("gop=%d", fps), "header-mode=1", "!",
			"h264parse", "!",
			"rtph264pay", "pt=96", "mtu=1200", "config-interval=-1", "aggregate-mode=zero-latency", "!",
			"udpsink", "host=127.0.0.1", fmt.Sprintf("port=%d", port), "sync=false", "async=false"}
	case "v4l2m2m":
		a := append(base, in...)
		a = append(a, "-c:v", "h264_v4l2m2m", "-pix_fmt", "yuv420p", "-num_capture_buffers", "8")
		a = append(a, rate...)
		a = append(a, "-bsf:v", "dump_extra")
		return append(a, rtpOut...)
	default:
		a := append(base, in...)
		a = append(a, "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-profile:v", "baseline", "-pix_fmt", "yuv420p")
		a = append(a, rate...)
		a = append(a, "-maxrate", fmt.Sprintf("%dk", br), "-bufsize", fmt.Sprintf("%dk", max(500, br/8)), "-x264-params", "repeat-headers=1:scenecut=0")
		return append(a, rtpOut...)
	}
}

func (c *Capture) encode(ctx context.Context, s Signal) error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadBuffer(4 << 20)
	if c.sim == nil {
		// HDMI-Eingänge übernehmen das erkannte Format erst auf Anweisung. USB-Grabber kennen das nicht.
		exec.CommandContext(ctx, "v4l2-ctl", "-d", c.cfg.Source, "--set-dv-bt-timings", "query").Run()
	}
	args := c.command(s, conn.LocalAddr().(*net.UDPAddr).Port)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.WaitDelay = 2 * time.Second
	stderr, _ := cmd.StderrPipe()
	if c.sim != nil {
		in, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		go func() { c.sim.Run(in, c.fps(60)); in.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	slog.Info("Encoder läuft", "encoder", args[0], "signal", fmt.Sprintf("%dx%d@%d", s.Width, s.Height, s.FPS))
	var last string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			last = sc.Text()
			slog.Debug("Encoder", "msg", last)
		}
	}()
	go func() { // Signalwechsel und Leerlauf überwachen
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !c.wanted() {
					cancel()
					return
				}
				if n, err := c.probe(); err == nil && n != s {
					c.set(n, "")
					cancel()
					return
				}
			}
		}
	}()
	buf := make([]byte, 2048)
	go func() {
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			p := &rtp.Packet{}
			if p.Unmarshal(append([]byte(nil), buf[:n]...)) == nil && p.PayloadType == 96 {
				c.out(p)
			}
		}
	}()
	<-done
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if last != "" {
		return fmt.Errorf("%s", last)
	}
	return err
}
