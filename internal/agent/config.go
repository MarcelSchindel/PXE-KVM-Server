package agent

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// Config ist die Datei /etc/pxekvm/agent.json auf der KVM-Box.
type Config struct {
	Server      string `json:"server"`      // https://10.10.1.50
	Token       string `json:"token"`       // Zugang dieser Box
	Fingerprint string `json:"fingerprint"` // SHA-256 des Serverzertifikats (hex)

	Source  string `json:"source"`  // "sim" oder Gerätepfad wie /dev/video0
	Encoder string `json:"encoder"` // x264, v4l2m2m, rockchip, custom
	Command string `json:"command"` // nur bei custom, Platzhalter {device} {width} {height} {fps} {bitrate} {port}
	Bitrate int    `json:"bitrate"` // kbit/s
	FPS     int    `json:"fps"`     // höchstens; 0 = wie das Signal
	EDID    string `json:"edid"`    // 1080p60, 1080p50, none oder Pfad zu einer EDID-Datei

	UDPPort  int    `json:"udpPort"` // ein fester Port für alle Videoverbindungen
	DataDir  string `json:"dataDir"`
	Gadget   bool   `json:"gadget"`   // USB-Gadget einrichten
	GPIOChip string `json:"gpioChip"` // z. B. gpiochip0, leer = keine Power-Steuerung
	GPIO     struct {
		Power     int  `json:"power"`
		Reset     int  `json:"reset"`
		LED       int  `json:"led"` // -1 = nicht angeschlossen
		LEDInvert bool `json:"ledInvert"`
	} `json:"gpio"`
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Encoder: "x264", Bitrate: 12000, EDID: "1080p60", UDPPort: 8189, DataDir: "/var/lib/pxekvm-agent", Gadget: true}
	c.GPIO.LED = -1
	if err := json.Unmarshal(b, c); err != nil {
		return nil, err
	}
	c.Server = strings.TrimRight(c.Server, "/")
	if c.Server == "" || c.Token == "" || c.Source == "" {
		return nil, errors.New("server, token und source müssen gesetzt sein")
	}
	if !strings.HasPrefix(c.Server, "https://") {
		return nil, errors.New("server muss mit https:// beginnen")
	}
	if c.Source == "sim" {
		c.Gadget, c.GPIOChip = false, ""
	}
	return c, nil
}
