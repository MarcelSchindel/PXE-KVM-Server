package agent

import (
	"fmt"
	"os"
	"os/exec"
)

// buildEDID erzeugt eine EDID, mit der sich die Box als Full-HD-Monitor meldet.
func buildEDID(hz int) []byte {
	b := make([]byte, 256)
	copy(b, []byte{0, 255, 255, 255, 255, 255, 255, 0})
	b[8], b[9] = 0x43, 0x0d // "PXM": P=16 X=24 M=13
	b[10], b[11] = 1, 0
	b[12] = 1
	b[16], b[17] = 1, 36 // 2026
	b[18], b[19] = 1, 3
	b[20] = 0x80 // digital
	b[21], b[22], b[23], b[24] = 52, 29, 120, 0x0e
	copy(b[25:], []byte{0xee, 0x91, 0xa3, 0x54, 0x4c, 0x99, 0x26, 0x0f, 0x50, 0x54}) // sRGB
	b[35], b[36] = 0x21, 0x08                                                        // 640x480, 800x600, 1024x768 bei 60 Hz
	for i := 38; i < 54; i++ {
		b[i] = 1
	}
	hbl := 280 // 1080p60: 2200 x 1125 bei 148,5 MHz
	hfp := 88
	if hz == 50 {
		hbl, hfp = 720, 528
	}
	copy(b[54:], dtd(14850, 1920, hbl, hfp, 44, 1080, 45, 4, 5))
	copy(b[72:], dtd(7425, 1280, 370, 110, 40, 720, 30, 5, 5))
	copy(b[90:], append([]byte{0, 0, 0, 0xfc, 0}, []byte("PXE-KVM\n     ")...))
	copy(b[108:], []byte{0, 0, 0, 0xfd, 0, 49, 61, 30, 70, 15, 0, 10, 32, 32, 32, 32, 32, 32})
	b[126] = 1
	checksum(b[:128])

	e := b[128:]
	e[0], e[1] = 2, 3
	pref := byte(16) // VIC 16 = 1080p60, 31 = 1080p50
	if hz == 50 {
		pref = 31
	}
	blocks := []byte{0x43, 0x80 | pref, 4, 19, // Video: bevorzugt, 720p60, 720p50
		0x65, 0x03, 0x0c, 0, 0x10, 0, // HDMI-Kennung
		0xe2, 0x00, 0xca} // RGB-Bereich wählbar, kein Overscan
	copy(e[4:], blocks)
	e[2] = byte(4 + len(blocks))
	e[3] = 0x81
	checksum(e)
	return b
}

func dtd(clk10k, ha, hbl, hfp, hsw, va, vbl, vfp, vsw int) []byte {
	return []byte{byte(clk10k), byte(clk10k >> 8), byte(ha), byte(hbl), byte(ha>>8<<4 | hbl>>8),
		byte(va), byte(vbl), byte(va>>8<<4 | vbl>>8), byte(hfp), byte(hsw), byte(vfp<<4 | vsw),
		byte(hfp>>8<<6 | hsw>>8<<4), 0x08, 0x22, 0x21, 0, 0, 0x1e}
}

func checksum(b []byte) {
	var s byte
	for _, v := range b[:127] {
		s += v
	}
	b[127] = -s
}

func applyEDID(c *Config) error {
	var path string
	switch c.EDID {
	case "none", "":
		return nil
	case "1080p60", "1080p50":
		hz := 60
		if c.EDID == "1080p50" {
			hz = 50
		}
		path = c.DataDir + "/edid.bin"
		if err := os.WriteFile(path, buildEDID(hz), 0o644); err != nil {
			return err
		}
	default:
		path = c.EDID
	}
	out, err := exec.Command("v4l2-ctl", "-d", c.Source, "--set-edid=file="+path+",format=raw", "--fix-edid-checksums").CombinedOutput()
	if err != nil {
		return fmt.Errorf("EDID setzen: %v: %s", err, out)
	}
	return nil
}
