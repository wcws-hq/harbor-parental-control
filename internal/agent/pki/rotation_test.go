package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCA stores a self-signed root with the given validity in dir.
func writeCA(t *testing.T, dir string, notBefore, notAfter time.Time) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := serialNumber()
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: CommonName},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, CertFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, KeyFile), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600); err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestRotationDue(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		isCA       bool
		start, end time.Time
		want       bool
	}{
		{"fresh", true, now.Add(-time.Hour), now.Add(caLifetime), false},
		{"half way", true, now.Add(-caLifetime / 2), now.Add(caLifetime / 2), false},
		{"just outside the window", true, now.Add(-caLifetime + caRotateBefore + time.Hour), now.Add(caRotateBefore + time.Hour), false},
		{"inside the window", true, now.Add(-caLifetime + caRotateBefore - time.Hour), now.Add(caRotateBefore - time.Hour), true},
		{"expired", true, now.Add(-caLifetime - time.Hour), now.Add(-time.Hour), true},
		{"ten year root from before the shorter life", true, now.Add(-time.Hour), now.Add(10 * 365 * 24 * time.Hour), true},
		{"not a CA", false, now.Add(-time.Hour), now.Add(caLifetime), true},
	}
	for _, c := range cases {
		cert := &x509.Certificate{IsCA: c.isCA, NotBefore: c.start, NotAfter: c.end}
		if got := rotationDue(cert, now); got != c.want {
			t.Errorf("%s: rotationDue = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLegacyTenYearRootIsReplaced(t *testing.T) {
	dir := t.TempDir()
	old := writeCA(t, dir, time.Now().Add(-time.Hour), time.Now().Add(10*365*24*time.Hour))
	ca, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ca.Certificate().Equal(old) {
		t.Fatal("a root issued for ten years must be replaced")
	}
	if left := ca.Certificate().NotAfter.Sub(time.Now()); left > caLifetime+time.Minute {
		t.Fatalf("replacement lives %v", left)
	}
	again, err := LoadOrCreate(dir)
	if err != nil || !again.Certificate().Equal(ca.Certificate()) {
		t.Fatalf("the replacement must be kept on the next load: %v", err)
	}
}

func TestRootNearExpiryIsReplacedBeforeItExpires(t *testing.T) {
	dir := t.TempDir()
	old := writeCA(t, dir, time.Now().Add(-caLifetime+30*24*time.Hour), time.Now().Add(30*24*time.Hour))
	ca, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ca.Certificate().Equal(old) || !ca.Certificate().NotAfter.After(old.NotAfter) {
		t.Fatal("a root close to expiry must be replaced by a longer-lived one")
	}
}

func TestHealthyRootIsKept(t *testing.T) {
	dir := t.TempDir()
	old := writeCA(t, dir, time.Now().Add(-24*time.Hour), time.Now().Add(caLifetime-24*time.Hour))
	ca, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ca.Certificate().Equal(old) {
		t.Fatal("a healthy root must be kept")
	}
}
