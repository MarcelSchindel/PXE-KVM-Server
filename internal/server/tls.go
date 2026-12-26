package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// certStore lädt das Zertifikat und übernimmt erneuerte Dateien ohne Neustart.
type certStore struct {
	cert, key string
	mu        sync.Mutex
	cur       *tls.Certificate
	mod       time.Time
	own       bool // selbst signiert
}

func newCertStore(cfg *Config) (*certStore, error) {
	c := &certStore{cert: cfg.TLSCert, key: cfg.TLSKey}
	if c.cert == "" {
		c.own = true
		c.cert, c.key = filepath.Join(cfg.DataDir, "tls.crt"), filepath.Join(cfg.DataDir, "tls.key")
		if _, err := os.Stat(c.cert); errors.Is(err, os.ErrNotExist) {
			if err := selfSigned(c.cert, c.key); err != nil {
				return nil, err
			}
		}
	}
	_, err := c.get(nil)
	return c, err
}

func (c *certStore) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := os.Stat(c.cert)
	if err == nil && (c.cur == nil || st.ModTime() != c.mod) {
		p, perr := tls.LoadX509KeyPair(c.cert, c.key)
		if perr == nil {
			c.cur, c.mod = &p, st.ModTime()
		} else {
			err = perr
		}
	}
	if c.cur == nil {
		return nil, err
	}
	return c.cur, nil
}

// fingerprint liefert den Zertifikats-Fingerabdruck; bei öffentlichen
// Zertifikaten ist er leer, weil sie sich bei jeder Erneuerung ändern.
func (c *certStore) fingerprint() string {
	if !c.own {
		return ""
	}
	p, err := c.get(nil)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(p.Certificate[0])
	return hex.EncodeToString(h[:])
}

func (c *certStore) pubkeyPin() string {
	p, err := c.get(nil)
	if err != nil || !c.own {
		return ""
	}
	x, err := x509.ParseCertificate(p.Certificate[0])
	if err != nil {
		return ""
	}
	h := sha256.Sum256(x.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(h[:])
}

func selfSigned(cert, key string) error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	sn, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	host, _ := os.Hostname()
	t := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: "PXE-KVM " + host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: []string{host, "localhost"}}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			t.IPAddresses = append(t.IPAddresses, n.IP)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return err
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func certFP(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}
