package agent

import (
	"errors"
	"sync"
	"time"

	"github.com/warthog618/go-gpiocdev"
)

// ATX steuert Power und Reset über Optokoppler und liest die Power-LED.
type ATX struct {
	mu                sync.Mutex
	power, reset, led *gpiocdev.Line
}

func NewATX(c *Config) (*ATX, error) {
	a := &ATX{}
	var err error
	if a.power, err = gpiocdev.RequestLine(c.GPIOChip, c.GPIO.Power, gpiocdev.AsOutput(0), gpiocdev.WithConsumer("pxekvm")); err != nil {
		return nil, err
	}
	if a.reset, err = gpiocdev.RequestLine(c.GPIOChip, c.GPIO.Reset, gpiocdev.AsOutput(0), gpiocdev.WithConsumer("pxekvm")); err != nil {
		return nil, err
	}
	if c.GPIO.LED >= 0 {
		opts := []gpiocdev.LineReqOption{gpiocdev.AsInput, gpiocdev.WithConsumer("pxekvm")}
		if c.GPIO.LEDInvert {
			opts = append(opts, gpiocdev.AsActiveLow)
		}
		if a.led, err = gpiocdev.RequestLine(c.GPIOChip, c.GPIO.LED, opts...); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *ATX) State() string {
	if a.led == nil {
		return "unknown"
	}
	v, err := a.led.Value()
	if err != nil {
		return "unknown"
	}
	if v == 1 {
		return "on"
	}
	return "off"
}

func (a *ATX) Do(action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	press := func(l *gpiocdev.Line, d time.Duration) error {
		if err := l.SetValue(1); err != nil {
			return err
		}
		time.Sleep(d)
		return l.SetValue(0)
	}
	switch action {
	case "on":
		if a.State() == "on" {
			return nil
		}
		return press(a.power, 300*time.Millisecond)
	case "press":
		return press(a.power, 300*time.Millisecond)
	case "off":
		if a.State() == "off" {
			return nil // sonst würde langes Drücken einschalten
		}
		return press(a.power, 5500*time.Millisecond)
	case "reset":
		return press(a.reset, 300*time.Millisecond)
	}
	return errors.New("unbekannte Power-Aktion")
}
