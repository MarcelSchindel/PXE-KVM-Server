package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	k := argon2.IDKey([]byte(pw), salt, 3, 64*1024, 2, 32)
	return base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(k)
}

func checkPassword(hash, pw string) bool {
	a, b, _ := strings.Cut(hash, "$")
	salt, _ := base64.RawStdEncoding.DecodeString(a)
	want, _ := base64.RawStdEncoding.DecodeString(b)
	got := argon2.IDKey([]byte(pw), salt, 3, 64*1024, 2, 32)
	return len(want) == 32 && subtle.ConstantTimeCompare(got, want) == 1
}

func totpAt(secret string, counter int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	var m [8]byte
	binary.BigEndian.PutUint64(m[:], uint64(counter))
	h := hmac.New(sha1.New, key)
	h.Write(m[:])
	sum := h.Sum(nil)
	o := sum[19] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[o:])&0x7fffffff)%1000000)
}

// checkTOTP liefert das benutzte Zeitfenster; jedes Fenster gilt nur einmal.
func checkTOTP(secret, code string, last int64) (int64, bool) {
	c := time.Now().Unix() / 30
	code = strings.ReplaceAll(code, " ", "")
	for _, k := range []int64{c, c - 1, c + 1} {
		if k > last && subtle.ConstantTimeCompare([]byte(totpAt(secret, k)), []byte(code)) == 1 {
			return k, true
		}
	}
	return 0, false
}

func newTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// sha512Crypt erzeugt das $6$-Format aus /etc/shadow für die Linux-Installer.
func sha512Crypt(pw, salt string) string {
	p, s := []byte(pw), []byte(salt)
	h := sha512.New()
	sum := func(parts ...[]byte) []byte {
		h.Reset()
		for _, x := range parts {
			h.Write(x)
		}
		return h.Sum(nil)
	}
	rep := func(d []byte, n int) []byte {
		var o []byte
		for len(o) < n {
			o = append(o, d...)
		}
		return o[:n]
	}
	b := sum(p, s, p)
	a := append(append(append([]byte{}, p...), s...), rep(b, len(p))...)
	for i := len(p); i > 0; i >>= 1 {
		if i&1 == 1 {
			a = append(a, b...)
		} else {
			a = append(a, p...)
		}
	}
	A := sum(a)
	P := rep(sum([]byte(strings.Repeat(pw, len(p)))), len(p))
	S := rep(sum([]byte(strings.Repeat(salt, 16+int(A[0])))), len(s))
	c := A
	for i := 0; i < 5000; i++ {
		var x []byte
		if i&1 == 1 {
			x = append(x, P...)
		} else {
			x = append(x, c...)
		}
		if i%3 != 0 {
			x = append(x, S...)
		}
		if i%7 != 0 {
			x = append(x, P...)
		}
		if i&1 == 1 {
			x = append(x, c...)
		} else {
			x = append(x, P...)
		}
		c = sum(x)
	}
	var out strings.Builder
	enc := func(a, b, d byte, n int) {
		w := uint(a)<<16 | uint(b)<<8 | uint(d)
		for ; n > 0; n-- {
			out.WriteByte(cryptAlphabet[w&63])
			w >>= 6
		}
	}
	x, y, z := 0, 21, 42
	for i := 0; i < 21; i++ {
		enc(c[x], c[y], c[z], 4)
		x, y, z = y+1, z+1, x+1
	}
	enc(0, 0, c[63], 2)
	return "$6$" + salt + "$" + out.String()
}

func shadowHash(pw string) string { return sha512Crypt(pw, randHex(8)) }
