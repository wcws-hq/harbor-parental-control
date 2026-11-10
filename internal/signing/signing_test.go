package signing

import (
	"strings"
	"testing"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("archive bytes")
	sig := Sign(priv, data)
	if len(strings.TrimSpace(sig)) != SignatureHexLen || !strings.HasSuffix(sig, "\n") {
		t.Fatalf("signature file %q", sig)
	}
	if err := Verify(pub, data, sig); err != nil {
		t.Fatal(err)
	}
	if Verify(pub, []byte("other"), sig) == nil {
		t.Fatal("a signature must not verify other data")
	}
	if Verify(pub, data, "zz") == nil || Verify(pub, data, sig[:len(sig)-3]) == nil {
		t.Fatal("malformed signatures must be refused")
	}
	pub2, _, _ := GenerateKey()
	if Verify(pub2, data, sig) == nil {
		t.Fatal("another key must not verify")
	}
}

func TestKeyEncodingRoundTrip(t *testing.T) {
	pub, priv, _ := GenerateKey()
	got, err := ParsePrivateKey(EncodePrivateKey(priv))
	if err != nil || !got.Equal(priv) {
		t.Fatalf("private key round trip: %v", err)
	}
	gotPub, err := ParsePublicKey(EncodePublicKey(pub) + "\n")
	if err != nil || !gotPub.Equal(pub) {
		t.Fatalf("public key round trip: %v", err)
	}
}

func TestParseKeysRejectBadInput(t *testing.T) {
	for _, bad := range []string{"", "abc", strings.Repeat("g", 64), strings.Repeat("A", 64), strings.Repeat("a", 62)} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Errorf("public key %q accepted", bad)
		}
	}
	for _, bad := range []string{"", strings.Repeat("a", 63), strings.Repeat("a", 128)} {
		if _, err := ParsePrivateKey(bad); err == nil {
			t.Errorf("private key %q accepted", bad)
		}
	}
}
