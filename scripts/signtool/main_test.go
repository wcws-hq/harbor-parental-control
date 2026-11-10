package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harbor/internal/signing"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	var out bytes.Buffer
	if err := run([]string{"keygen", key}, &out); err != nil {
		t.Fatal(err)
	}
	pubText := strings.TrimSpace(out.String())
	if st, err := os.Stat(key); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	if err := run([]string{"keygen", key}, &out); err == nil {
		t.Fatal("keygen must not overwrite an existing key")
	}

	out.Reset()
	if err := run([]string{"pubkey", key}, &out); err != nil || strings.TrimSpace(out.String()) != pubText {
		t.Fatalf("pubkey = %q, %v; want %q", out.String(), err, pubText)
	}

	archive := filepath.Join(dir, "harbor.zip")
	if err := os.WriteFile(archive, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"sign", key, archive}, &out); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(archive + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := signing.ParsePublicKey(pubText)
	if err != nil {
		t.Fatal(err)
	}
	if err := signing.Verify(pub, []byte("payload"), string(sig)); err != nil {
		t.Fatal(err)
	}
}

func TestRunRejectsBadUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"keygen"}, {"sign", "k"}, {"pubkey"}} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
