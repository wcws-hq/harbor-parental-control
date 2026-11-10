// Command signtool makes and uses the offline key that signs the Harbor
// installer archives. It is run by scripts/build.sh and scripts/gen-signing-key.sh.
//
//	signtool keygen KEYFILE        write a new private key (mode 0600), print the public key
//	signtool pubkey KEYFILE        print the public key of a key file
//	signtool sign KEYFILE FILE     write FILE.sig next to FILE
package main

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"

	"harbor/internal/signing"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "signtool:", err)
		os.Exit(1)
	}
}

func readKey(path string) (ed25519.PrivateKey, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return signing.ParsePrivateKey(string(text))
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: signtool keygen KEYFILE | pubkey KEYFILE | sign KEYFILE FILE")
	}
	switch args[0] {
	case "keygen":
		if len(args) != 2 {
			return errors.New("usage: signtool keygen KEYFILE")
		}
		pub, priv, err := signing.GenerateKey()
		if err != nil {
			return err
		}
		// O_EXCL: never replace an existing key, which would orphan every signature.
		f, err := os.OpenFile(args[1], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(f, signing.EncodePrivateKey(priv)); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Fprintln(out, signing.EncodePublicKey(pub))
	case "pubkey":
		if len(args) != 2 {
			return errors.New("usage: signtool pubkey KEYFILE")
		}
		priv, err := readKey(args[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, signing.EncodePublicKey(priv.Public().(ed25519.PublicKey)))
	case "sign":
		if len(args) != 3 {
			return errors.New("usage: signtool sign KEYFILE FILE")
		}
		priv, err := readKey(args[1])
		if err != nil {
			return err
		}
		data, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		if err := os.WriteFile(args[2]+".sig", []byte(signing.Sign(priv, data)), 0o644); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}
