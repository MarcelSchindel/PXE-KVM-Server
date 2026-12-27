package server

import (
	"encoding/hex"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf16"
)

func loadOption(attr byte, name, file string) string {
	u := func(s string) (b []byte) {
		for _, c := range append(utf16.Encode([]rune(s)), 0) {
			b = append(b, byte(c), byte(c>>8))
		}
		return
	}
	hd := append([]byte{4, 1, 42, 0}, make([]byte, 38)...)
	copy(hd[24:], []byte{0x04, 0x03, 0x02, 0x01, 0x06, 0x05, 0x08, 0x07, 9, 10, 11, 12, 13, 14, 15, 16})
	hd[40], hd[41] = 2, 2
	f := u(file)
	p := append(append(append(hd, 4, 4, byte(4+len(f)), 0), f...), 0x7f, 0xff, 4, 0)
	b := append([]byte{attr, 0, 0, 0, byte(len(p)), 0}, u(name)...)
	return hex.EncodeToString(append(append(b, p...), "WINDOWS"...))
}

func TestLocalScript(t *testing.T) {
	e := setup(t)
	get := func(q string) string {
		w := httptest.NewRecorder()
		e.s.localScript(w, httptest.NewRequest("GET", "/local.ipxe?"+q, nil))
		return w.Body.String()
	}
	if o := get("order=03000a00"); !strings.Contains(o, "e=${efi/Boot0003:hexraw}&e=${efi/Boot000A:hexraw}") {
		t.Error(o)
	}
	const id = "01020304-0506-0708-090a-0b0c0d0e0f10"
	o := get("e=&e=zz&e=" + loadOption(0, "aus", `\EFI\aus\x.efi`) + "&e=" + loadOption(1, "debian", `\EFI\debian\shimx64.efi`) + "&e=" + loadOption(1, "Böse", `\EFI\a ${x}.efi`) + "&e=" + loadOption(1, "Windows Boot Manager", windowsLoader))
	a, b := strings.Index(o, "--uuid "+id+` --filename \EFI\debian\shimx64.efi ||`), strings.Index(o, "--uuid "+id+" --filename "+windowsLoader+" ||")
	if a < 0 || b < a || strings.Contains(o, "aus") || strings.Contains(o, "${") || !strings.HasSuffix(o, "exit 1\n") {
		t.Error(o)
	}
	full := loadOption(1, "debian", `\EFI\debian\shimx64.efi`)
	for i := range full { // abgeschnittene Daten dürfen nichts zum Absturz bringen
		parseLoadOption(full[:i])
	}
	if o := get(""); !strings.Contains(o, windowsLoader) {
		t.Error(o)
	}
}

func TestMenuStays(t *testing.T) {
	e := setup(t)
	if m := e.s.bootMenu("pc", "efi-x86_64"); !strings.Contains(m, "set zeit 0\n:menue") {
		t.Error("Das Menü darf ohne Einstellung nicht von selbst verschwinden")
	}
	e.s.saveSetting("pxe", pxeSettings{Enabled: true, MenuSeconds: 30})
	if m := e.s.bootMenu("pc", "efi-x86_64"); !strings.Contains(m, "set zeit 30000\n:menue") {
		t.Error("Eingestellte Zeit fehlt")
	}
}
