package agent

import (
	"encoding/binary"
	"sync"
)

// Sink nimmt fertige USB-HID-Reports entgegen.
type Sink interface {
	Keyboard(report [8]byte)
	AbsMouse(buttons byte, x, y uint16, wheel int8)
	RelMouse(buttons byte, dx, dy int8, wheel int8)
}

// Input übersetzt die Nachrichten der Browser in HID-Reports.
type Input struct {
	mu      sync.Mutex
	sink    Sink
	mods    byte
	keys    []byte
	buttons byte
	x, y    uint16
}

func NewInput(s Sink) *Input { return &Input{sink: s} }

// Nachrichtentypen, siehe web/src/kvm/protocol.ts.
const (
	msgKey     = 1 // usage, down
	msgMove    = 2 // seq u32, x u16, y u16
	msgButtons = 3 // seq u32, mask, x u16, y u16
	msgWheel   = 5 // i8
	msgRelease = 6
	msgRel     = 7 // dx i16, dy i16
	msgRelBtn  = 9 // mask
)

// Session gehört zu genau einem Browser und verwirft überholte Mausbewegungen.
type Session struct {
	in      *Input
	mu      sync.Mutex
	lastSeq uint32
}

func (in *Input) Session() *Session { return &Session{in: in} }

func (s *Session) fresh(seq uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= s.lastSeq {
		return false
	}
	s.lastSeq = seq
	return true
}

func (s *Session) Handle(b []byte) {
	if len(b) == 0 {
		return
	}
	in, p := s.in, b[1:]
	switch b[0] {
	case msgKey:
		if len(p) == 2 {
			in.Key(p[0], p[1] != 0)
		}
	case msgMove:
		if len(p) == 8 && s.fresh(binary.BigEndian.Uint32(p)) {
			in.moveTo(binary.BigEndian.Uint16(p[4:]), binary.BigEndian.Uint16(p[6:]), nil)
		}
	case msgButtons:
		if len(p) == 9 {
			// Klicks zählen immer, die Nummer sperrt nur ältere Bewegungen.
			s.fresh(binary.BigEndian.Uint32(p))
			m := p[4]
			in.moveTo(binary.BigEndian.Uint16(p[5:]), binary.BigEndian.Uint16(p[7:]), &m)
		}
	case msgWheel:
		if len(p) == 1 {
			in.mu.Lock()
			in.sink.AbsMouse(in.buttons, in.x, in.y, int8(p[0]))
			in.mu.Unlock()
		}
	case msgRelease:
		in.ReleaseAll()
	case msgRel:
		if len(p) == 4 {
			in.moveBy(int(int16(binary.BigEndian.Uint16(p))), int(int16(binary.BigEndian.Uint16(p[2:]))))
		}
	case msgRelBtn:
		if len(p) == 1 {
			in.mu.Lock()
			in.buttons = p[0] & 0x1f
			in.sink.RelMouse(in.buttons, 0, 0, 0)
			in.mu.Unlock()
		}
	}
}

func (in *Input) moveTo(x, y uint16, mask *byte) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.x, in.y = min(x, 32767), min(y, 32767)
	if mask != nil {
		in.buttons = *mask & 0x1f
	}
	in.sink.AbsMouse(in.buttons, in.x, in.y, 0)
}

func (in *Input) moveBy(dx, dy int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for dx != 0 || dy != 0 {
		sx, sy := max(-127, min(127, dx)), max(-127, min(127, dy))
		in.sink.RelMouse(in.buttons, int8(sx), int8(sy), 0)
		dx, dy = dx-sx, dy-sy
	}
}

// Key drückt oder löst eine Taste (USB-HID-Usage, 0xE0–0xE7 sind Umschalttasten).
func (in *Input) Key(usage byte, down bool) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if usage >= 0xE0 && usage <= 0xE7 {
		bit := byte(1) << (usage - 0xE0)
		if down {
			in.mods |= bit
		} else {
			in.mods &^= bit
		}
	} else if usage != 0 {
		i := indexByte(in.keys, usage)
		switch {
		case down && i < 0 && len(in.keys) < 6:
			in.keys = append(in.keys, usage)
		case !down && i >= 0:
			in.keys = append(in.keys[:i], in.keys[i+1:]...)
		default:
			return
		}
	}
	in.flushKeys()
}

func (in *Input) flushKeys() {
	var r [8]byte
	r[0] = in.mods
	copy(r[2:], in.keys)
	in.sink.Keyboard(r)
}

// ReleaseAll löst alles, damit nach einem Verbindungsabbruch nichts hängen bleibt.
func (in *Input) ReleaseAll() {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.mods, in.keys = 0, nil
	in.flushKeys()
	if in.buttons != 0 {
		in.buttons = 0
		in.sink.AbsMouse(0, in.x, in.y, 0)
		in.sink.RelMouse(0, 0, 0, 0)
	}
}

func indexByte(s []byte, b byte) int {
	for i, v := range s {
		if v == b {
			return i
		}
	}
	return -1
}
