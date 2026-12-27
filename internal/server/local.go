package server

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Start von der Festplatte. Im BIOS reicht dafür das Ende von iPXE. Unter UEFI hängt es vom Board ab,
// was danach kommt: Wurde der Netzwerk-Start von Hand gewählt, zeigen manche nur wieder ihre Auswahl.
// Deshalb startet iPXE das System selbst. Welches, sagt die Startreihenfolge der Firmware:
// Erst schickt der Rechner die Reihenfolge, dann die Einträge, zuletzt kommt der Startbefehl.
const toDisk = `:local
console ||
echo
echo Start von der Festplatte ...
iseq ${platform} efi || exit 0
chain --replace %s/local.ipxe?order=${efi/BootOrder:hexraw} ||
exit 1
`

func (s *Server) toDisk() string { return fmt.Sprintf(toDisk, s.bootBase()) }

// localBoot startet nach einem Hinweis von der Festplatte.
func (s *Server) localBoot(text string) string {
	return "#!ipxe\necho\necho PXE-KVM: " + menuText(text) + "\nsleep 1\n" + s.toDisk()
}

const windowsLoader = `\EFI\Microsoft\Boot\bootmgfw.efi`

func (s *Server) localScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	fmt.Fprint(w, "#!ipxe\n")
	if q.Has("e") {
		for _, e := range q["e"] {
			if guid, file, ok := parseLoadOption(e); ok {
				fmt.Fprintf(w, "sanboot --no-describe --drive 0 --uuid %s --filename %s ||\n", guid, file)
			}
		}
	} else if order, err := hex.DecodeString(q.Get("order")); err == nil && len(order) >= 2 {
		var u strings.Builder
		for i := 0; i+1 < len(order) && i < 32; i += 2 {
			fmt.Fprintf(&u, "&e=${efi/Boot%04X:hexraw}", binary.LittleEndian.Uint16(order[i:]))
		}
		fmt.Fprintf(w, "chain --replace %s/local.ipxe?%s ||\n", s.bootBase(), u.String()[1:])
	}
	// Nichts Brauchbares gefunden: Windows am üblichen Ort versuchen, sonst entscheidet die Firmware.
	fmt.Fprintf(w, "sanboot --no-describe --drive 0 --filename %s ||\nexit 1\n", windowsLoader)
}

var loaderPath = regexp.MustCompile(`^(\\[A-Za-z0-9._+~-]+)+$`)

// parseLoadOption liest aus einem Starteintrag (EFI_LOAD_OPTION) die Partition und das Startprogramm.
// Einträge ohne beides, zum Beispiel Netzwerk, USB oder Firmware-Menüs, werden übergangen.
func parseLoadOption(h string) (guid, file string, ok bool) {
	b, err := hex.DecodeString(h)
	if err != nil || len(b) < 8 || binary.LittleEndian.Uint32(b)&1 == 0 { // Bit 0: Eintrag ist aktiv
		return
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	b = b[6:]
	for len(b) >= 2 && (b[0] != 0 || b[1] != 0) { // Beschreibung überspringen
		b = b[2:]
	}
	if len(b) < 2+n {
		return
	}
	for b = b[2 : 2+n]; len(b) >= 4; {
		l := int(binary.LittleEndian.Uint16(b[2:]))
		if l < 4 || l > len(b) || b[0] == 0x7f {
			break
		}
		switch d := b[4:l]; {
		case b[0] == 4 && b[1] == 1 && len(d) >= 38 && d[37] == 2: // Partition mit GPT-Kennung
			g := d[20:36]
			guid = fmt.Sprintf("%08x-%04x-%04x-%x-%x", binary.LittleEndian.Uint32(g), binary.LittleEndian.Uint16(g[4:]), binary.LittleEndian.Uint16(g[6:]), g[8:10], g[10:])
		case b[0] == 4 && b[1] == 4: // Datei
			u := make([]uint16, len(d)/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(d[2*i:])
			}
			file += strings.TrimRight(string(utf16.Decode(u)), "\x00")
		}
		b = b[l:]
	}
	return guid, file, guid != "" && loaderPath.MatchString(file)
}
