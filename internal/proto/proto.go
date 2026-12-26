// Package proto beschreibt die Nachrichten zwischen Server und KVM-Box.
package proto

import "encoding/json"

// Msg ist der Umschlag für alle Nachrichten auf dem WebSocket.
// Anfragen tragen eine ID, die Antwort nutzt dieselbe ID mit Type "reply".
type Msg struct {
	ID    string          `json:"id,omitempty"`
	Type  string          `json:"type"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

const (
	TypeReply  = "reply"
	TypeStatus = "status"
	TypeOffer  = "offer"
	TypePower  = "power"
	TypeKeys   = "keys"
	TypeMount  = "media.mount"
	TypeEject  = "media.eject"
	// TypeDisconnect trennt alle Browser, z. B. nach einem Passwortwechsel.
	TypeDisconnect = "disconnect"
)

// Offer ist das WebRTC-Angebot eines Browsers.
type Offer struct {
	SDP      string `json:"sdp"`
	ReadOnly bool   `json:"readOnly"`
}

type Answer struct {
	SDP string `json:"sdp"`
}

// Power-Aktionen: "on" (kurz drücken, nur wenn aus), "press" (kurz drücken),
// "off" (5 s halten), "reset".
type Power struct {
	Action string `json:"action"`
}

// KeyStep drückt USB-HID-Tasten gemeinsam, wiederholt das und wartet danach.
type KeyStep struct {
	Keys       []byte `json:"keys"`
	Repeat     int    `json:"repeat,omitempty"`
	IntervalMS int    `json:"intervalMs,omitempty"`
	AfterMS    int    `json:"afterMs,omitempty"`
}

// MarshalJSON gibt Keys als Zahlenliste aus, nicht als Base64.
func (k KeyStep) MarshalJSON() ([]byte, error) {
	ks := make([]int, len(k.Keys))
	for i, b := range k.Keys {
		ks[i] = int(b)
	}
	return json.Marshal(map[string]any{"keys": ks, "repeat": k.Repeat, "intervalMs": k.IntervalMS, "afterMs": k.AfterMS})
}

func (k *KeyStep) UnmarshalJSON(b []byte) error {
	var v struct {
		Keys       []uint8Num `json:"keys"`
		Repeat     int        `json:"repeat"`
		IntervalMS int        `json:"intervalMs"`
		AfterMS    int        `json:"afterMs"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	k.Keys = make([]byte, len(v.Keys))
	for i, n := range v.Keys {
		k.Keys[i] = byte(n)
	}
	k.Repeat, k.IntervalMS, k.AfterMS = v.Repeat, v.IntervalMS, v.AfterMS
	return nil
}

type uint8Num uint16

type Keys struct {
	Steps []KeyStep `json:"steps"`
}

// Mount legt ein Image vom Server als virtuelles USB-Laufwerk ein.
type Mount struct {
	Path   string `json:"path"` // Pfad auf dem Server
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	CDROM  bool   `json:"cdrom"`
}

// Status meldet die KVM-Box regelmäßig und bei Änderungen.
type Status struct {
	Version   string  `json:"version"`
	Signal    bool    `json:"signal"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FPS       int     `json:"fps"`
	Encoder   string  `json:"encoder"`
	USB       bool    `json:"usb"`   // Zielrechner hat das USB-Gerät erkannt
	Power     string  `json:"power"` // on, off, unknown
	HasATX    bool    `json:"hasAtx"`
	Media     string  `json:"media"`
	MediaLoad float64 `json:"mediaLoad"` // 0..1 während des Ladens
	Viewers   int     `json:"viewers"`
	Simulated bool    `json:"simulated"`
	Error     string  `json:"error,omitempty"`
}
