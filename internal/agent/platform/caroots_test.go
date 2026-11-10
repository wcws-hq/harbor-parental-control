package platform

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"harbor/internal/agent/pki"
)

func selfSigned(t *testing.T, cn string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func TestHarborRootsFromPEMPicksOnlyHarborRoots(t *testing.T) {
	a, b, other := selfSigned(t, pki.CommonName), selfSigned(t, pki.CommonName), selfSigned(t, "Somebody Else")
	var bundle []byte
	for _, der := range [][]byte{a, other, b} {
		bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	bundle = append([]byte("SHA-1 hash: ignored text\n"), bundle...)

	got := harborRootsFromPEM(bundle)
	if len(got) != 2 || got[0].thumb != derThumbprint(a) || got[1].thumb != derThumbprint(b) {
		t.Fatalf("roots = %+v", got)
	}
	if strings.ToUpper(got[0].thumb) != got[0].thumb || len(got[0].thumb) != 40 {
		t.Fatalf("thumbprint %q is not 40 upper-case hex characters", got[0].thumb)
	}
}

func TestSupersededRoots(t *testing.T) {
	a, b, c := harborRoot{thumb: "AA"}, harborRoot{thumb: "BB"}, harborRoot{thumb: "CC"}

	got := supersededRoots([]harborRoot{a, b, c, b}, "bb")
	if len(got) != 2 || got[0].thumb != "AA" || got[1].thumb != "CC" {
		t.Fatalf("keeping BB: %+v", got)
	}
	if got := supersededRoots([]harborRoot{a, b}, ""); len(got) != 2 {
		t.Fatalf("teardown must remove every root: %+v", got)
	}
	if got := supersededRoots([]harborRoot{a}, "AA"); len(got) != 0 {
		t.Fatalf("the current root must stay: %+v", got)
	}
	if got := supersededRoots(nil, "AA"); got != nil {
		t.Fatalf("nothing trusted, nothing to remove: %+v", got)
	}
}
