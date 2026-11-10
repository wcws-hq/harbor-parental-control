// Package pki owns the local root CA that lets the filtering proxy show block
// pages and read search queries on HTTPS, and the short-lived leaf
// certificates it signs for each host.
package pki

import (
	"container/list"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// CertFile and KeyFile are the file names inside the data dir.
	CertFile = "ca.pem"
	KeyFile  = "ca.key"

	// CommonName is the subject of the root certificate.
	CommonName = "Harbor Local Filter"

	// caLifetime is short enough that a copied key stops being useful, and
	// caRotateBefore leaves time for the new root to be installed first.
	caLifetime     = 3 * 365 * 24 * time.Hour
	caRotateBefore = 60 * 24 * time.Hour

	leafLifetime = 24 * time.Hour
	leafBackdate = time.Hour
	// leaves are re-issued after this long so a cached one never nears expiry.
	leafCacheTTL = 12 * time.Hour
	defaultLRU   = 2048
)

// CA is a loaded root certificate with its signing key.
type CA struct {
	// CertPath is the PEM file the operating system trust store is given.
	CertPath string

	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	leafKey *ecdsa.PrivateKey
	now     func() time.Time

	mu    sync.Mutex
	max   int
	order *list.List // of *leafEntry, front = most recent
	byKey map[string]*list.Element
}

type leafEntry struct {
	host    string
	cert    *tls.Certificate
	expires time.Time
}

// LoadOrCreate loads the CA from dir, creating a new one when the files are
// missing, unusable, due for rotation or issued for longer than caLifetime.
// The private key is written with mode 0600. The operating system keeps
// trusting a root that is replaced here until platform.InstallCA trusts the new
// one and then withdraws every older root with Harbor's name.
func LoadOrCreate(dir string) (*CA, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	certPath := filepath.Join(dir, CertFile)
	keyPath := filepath.Join(dir, KeyFile)

	ca, err := load(certPath, keyPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			// The old root, if it is still trusted, is withdrawn when the new one is
			// installed; say why a root is being replaced.
			slog.Warn("replacing the local CA", "reason", err)
		}
		ca, err = create(certPath, keyPath)
		if err != nil {
			return nil, err
		}
	}
	lk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	ca.leafKey = lk
	ca.CertPath = certPath
	ca.now = time.Now
	ca.max = defaultLRU
	ca.order = list.New()
	ca.byKey = make(map[string]*list.Element)
	return ca, nil
}

func load(certPath, keyPath string) (*CA, error) {
	cb, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	kb, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	cb2, _ := pem.Decode(cb)
	kb2, _ := pem.Decode(kb)
	if cb2 == nil || kb2 == nil {
		return nil, errors.New("pki: bad PEM")
	}
	cert, err := x509.ParseCertificate(cb2.Bytes)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParseECPrivateKey(kb2.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) {
		return nil, errors.New("pki: key does not match certificate")
	}
	if rotationDue(cert, time.Now()) {
		return nil, errors.New("pki: certificate is not a usable CA")
	}
	return &CA{cert: cert, key: key}, nil
}

// rotationDue reports whether a root must be replaced: it is not a CA, it is
// within caRotateBefore of expiry, or it was issued with a longer life than
// caLifetime (a root from before the life was shortened).
func rotationDue(cert *x509.Certificate, now time.Time) bool {
	if !cert.IsCA || !now.Before(cert.NotAfter.Add(-caRotateBefore)) {
		return true
	}
	return cert.NotAfter.Sub(cert.NotBefore) > caLifetime+leafBackdate+time.Hour
}

func create(certPath, keyPath string) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: CommonName, Organization: []string{"Harbor"}},
		NotBefore:             now.Add(-leafBackdate),
		NotAfter:              now.Add(caLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600); err != nil {
		return nil, err
	}
	if err := writeAtomic(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return nil, err
	}
	return &CA{cert: cert, key: key}, nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func serialNumber() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
}

// Certificate is the parsed root certificate.
func (c *CA) Certificate() *x509.Certificate { return c.cert }

// Pool returns a pool trusting only this CA, for clients that should accept
// leaves it signed.
func (c *CA) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(c.cert)
	return p
}

// Fingerprint is the SHA-256 of the root certificate, hex encoded.
func (c *CA) Fingerprint() string {
	sum := sha256.Sum256(c.cert.Raw)
	return fmt.Sprintf("%x", sum[:])
}

// Leaf returns a certificate for host (a DNS name or an IP literal), issuing
// a new one when the cache has none. Safe for concurrent use.
func (c *CA) Leaf(host string) (*tls.Certificate, error) {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return nil, errors.New("pki: empty host")
	}
	now := c.now()

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[host]; ok {
		e := el.Value.(*leafEntry)
		if now.Before(e.expires) {
			c.order.MoveToFront(el)
			return e.cert, nil
		}
		c.order.Remove(el)
		delete(c.byKey, host)
	}
	cert, err := c.issue(host, now)
	if err != nil {
		return nil, err
	}
	c.byKey[host] = c.order.PushFront(&leafEntry{host: host, cert: cert, expires: now.Add(leafCacheTTL)})
	for c.order.Len() > c.max {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.byKey, last.Value.(*leafEntry).host)
	}
	return cert, nil
}

func (c *CA) issue(host string, now time.Time) (*tls.Certificate, error) {
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	cn := host
	if len(cn) > 64 {
		cn = cn[:64]
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-leafBackdate),
		NotAfter:              now.Add(leafLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tpl.IPAddresses = []net.IP{ip}
	} else {
		tpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, c.cert, &c.leafKey.PublicKey, c.key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: c.leafKey}, nil
}

// Cached reports how many leaves are currently cached.
func (c *CA) Cached() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
