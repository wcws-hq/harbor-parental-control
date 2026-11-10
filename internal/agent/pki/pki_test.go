package pki

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestLoadOrCreateIsStable(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint() != b.Fingerprint() {
		t.Fatal("CA changed between loads")
	}
	if a.Certificate().Subject.CommonName != CommonName {
		t.Fatalf("CN = %q", a.Certificate().Subject.CommonName)
	}
	if left := a.Certificate().NotAfter.Sub(time.Now()); left > caLifetime+time.Minute || left < caLifetime-time.Hour {
		t.Fatalf("CA lifetime = %v, want about %v", left, caLifetime)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dir, KeyFile))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("key mode = %v", st.Mode().Perm())
		}
	}
}

func TestBrokenKeyRegenerates(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, KeyFile), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint() == b.Fingerprint() {
		t.Fatal("expected a new CA after the key was corrupted")
	}
}

func TestLeafVerifies(t *testing.T) {
	ca, err := LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"example.com", "Sub.Example.COM.", "127.0.0.1", "::1", "xn--bcher-kva.example"} {
		leaf, err := ca.Leaf(host)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		c, err := x509.ParseCertificate(leaf.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		name := host
		if host == "Sub.Example.COM." {
			name = "sub.example.com"
		}
		_, err = c.Verify(x509.VerifyOptions{DNSName: name, Roots: ca.Pool()})
		if err != nil {
			t.Fatalf("%s: verify: %v", host, err)
		}
		if c.NotBefore.After(time.Now().Add(-50*time.Minute)) || c.NotAfter.After(time.Now().Add(25*time.Hour)) {
			t.Fatalf("%s: unexpected validity %v - %v", host, c.NotBefore, c.NotAfter)
		}
	}
	if _, err := ca.Leaf(" "); err == nil {
		t.Fatal("empty host accepted")
	}
}

func TestLeafCacheAndBound(t *testing.T) {
	ca, err := LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ca.max = 3
	first, _ := ca.Leaf("a.test")
	again, _ := ca.Leaf("a.test")
	if first != again {
		t.Fatal("leaf not cached")
	}
	for _, h := range []string{"b.test", "c.test", "d.test", "e.test"} {
		if _, err := ca.Leaf(h); err != nil {
			t.Fatal(err)
		}
	}
	if ca.Cached() != 3 {
		t.Fatalf("cache size = %d", ca.Cached())
	}
	after, _ := ca.Leaf("a.test")
	if after == first {
		t.Fatal("evicted entry came back from cache")
	}
}

func TestLeafExpiresFromCache(t *testing.T) {
	ca, err := LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca.now = func() time.Time { return now }
	a, _ := ca.Leaf("x.test")
	now = now.Add(13 * time.Hour)
	b, _ := ca.Leaf("x.test")
	if a == b {
		t.Fatal("stale leaf served")
	}
}
