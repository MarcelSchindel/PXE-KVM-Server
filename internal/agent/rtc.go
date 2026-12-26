package agent

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// RTC verteilt das Bild per WebRTC an die Browser und nimmt deren Eingaben an.
type RTC struct {
	api     *webrtc.API
	track   *webrtc.TrackLocalStaticRTP
	input   *Input
	viewers func(int) int
	conn    *net.UDPConn

	mu       sync.Mutex
	seqOff   uint16
	tsOff    uint32
	lastSeq  uint16
	lastTS   uint32
	lastSSRC uint32
	started  bool
	peers    map[*webrtc.PeerConnection]bool
}

func NewRTC(udpPort int, in *Input) (*RTC, error) {
	me := &webrtc.MediaEngine{}
	h264 := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "transport-cc"}}}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: h264, PayloadType: 102}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, err
	}
	ir.Add(playoutFactory{})
	se := webrtc.SettingEngine{}
	var udp *net.UDPConn
	if udpPort > 0 {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: udpPort})
		if err != nil {
			return nil, fmt.Errorf("UDP-Port %d: %w", udpPort, err)
		}
		conn.SetWriteBuffer(4 << 20)
		udp = conn
		se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
	}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICETimeouts(4*time.Second, 10*time.Second, time.Second)
	se.SetIncludeLoopbackCandidate(true)
	track, err := webrtc.NewTrackLocalStaticRTP(h264, "video", "pxekvm")
	if err != nil {
		return nil, err
	}
	return &RTC{api: webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)),
		track: track, input: in, conn: udp, peers: map[*webrtc.PeerConnection]bool{}, viewers: func(int) int { return 0 }}, nil
}

// WriteRTP hält Nummern und Zeitstempel über Encoder-Neustarts hinweg fortlaufend.
func (r *RTC) WriteRTP(p *rtp.Packet) {
	r.mu.Lock()
	if r.started && p.SSRC != r.lastSSRC {
		r.seqOff = r.lastSeq + 1 - p.SequenceNumber
		r.tsOff = r.lastTS + 3000 - p.Timestamp
	}
	r.lastSSRC, r.started = p.SSRC, true
	p.SequenceNumber += r.seqOff
	p.Timestamp += r.tsOff
	r.lastSeq, r.lastTS = p.SequenceNumber, p.Timestamp
	r.mu.Unlock()
	p.Header.Extension, p.Header.Extensions = false, nil
	r.track.WriteRTP(p)
}

// Accept beantwortet das Angebot eines Browsers.
func (r *RTC) Accept(sdp string, readOnly bool) (string, error) {
	r.mu.Lock()
	n := len(r.peers)
	r.mu.Unlock()
	if n >= 8 {
		return "", errors.New("zu viele gleichzeitige Verbindungen")
	}
	pc, err := r.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}
	sess := r.input.Session()
	var once sync.Once
	gone := func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.peers, pc)
			r.mu.Unlock()
			if !readOnly {
				r.input.ReleaseAll()
			}
			r.viewers(-1)
			pc.Close()
		})
	}
	r.mu.Lock()
	r.peers[pc] = true
	r.mu.Unlock()
	r.viewers(1)
	fail := func(err error) (string, error) { gone(); return "", err }

	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			go gone()
		}
	})
	time.AfterFunc(20*time.Second, func() { // nie zustande gekommene Verbindungen aufräumen
		if s := pc.ConnectionState(); s == webrtc.PeerConnectionStateNew || s == webrtc.PeerConnectionStateConnecting {
			gone()
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			if len(m.Data) > 0 && m.Data[0] == 8 { // Ping für die Latenzanzeige
				dc.Send(m.Data)
				return
			}
			if !readOnly && !m.IsString {
				sess.Handle(m.Data)
			}
		})
		if dc.Label() == "hid" {
			dc.OnClose(func() { go gone() })
		}
	})
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}); err != nil {
		return fail(err)
	}
	snd, err := pc.AddTrack(r.track)
	if err != nil {
		return fail(err)
	}
	go func() { // RTCP lesen, damit Nachforderungen bearbeitet werden
		b := make([]byte, 1500)
		for {
			if _, _, err := snd.Read(b); err != nil {
				return
			}
		}
	}()
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		return fail(err)
	}
	select {
	case <-gather:
	case <-time.After(3 * time.Second):
	}
	return pc.LocalDescription().SDP, nil
}

// CloseAll trennt alle Browser, z. B. wenn der Server den Zugang entzieht.
func (r *RTC) CloseAll() {
	r.mu.Lock()
	ps := make([]*webrtc.PeerConnection, 0, len(r.peers))
	for p := range r.peers {
		ps = append(ps, p)
	}
	r.mu.Unlock()
	for _, p := range ps {
		p.Close()
	}
}

// playoutFactory sagt dem Browser per Header-Erweiterung, dass er Bilder sofort
// anzeigen soll (Mindest- und Höchstpuffer 0).
type playoutFactory struct{}

func (playoutFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &playout{}, nil
}

type playout struct{ interceptor.NoOp }

func (*playout) BindLocalStream(info *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	id := 0
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == playoutDelayURI {
			id = e.ID
		}
	}
	if id == 0 {
		return w
	}
	return interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, a interceptor.Attributes) (int, error) {
		h.SetExtension(uint8(id), []byte{0, 0, 0})
		return w.Write(h, p, a)
	})
}
