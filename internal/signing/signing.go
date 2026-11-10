// Package signing holds the detached Ed25519 signatures that protect the
// installer archives.
//
// The build script signs every archive with an offline private key. The server
// publishes the public key inside the install scripts, and the scripts check
// the signature before they run anything from an archive. Keys and signatures
// are plain lowercase hex so a shell script and a PowerShell script can read
// them without extra tools.
package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// PublicKeyHexLen and SignatureHexLen are the lengths of the hex forms.
const (
	PublicKeyHexLen = 2 * ed25519.PublicKeySize
	SignatureHexLen = 2 * ed25519.SignatureSize
)

// GenerateKey makes a new key pair.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// EncodePrivateKey is the key file content: the 32-byte seed as hex.
func EncodePrivateKey(k ed25519.PrivateKey) string {
	return hex.EncodeToString(k.Seed()) + "\n"
}

// ParsePrivateKey reads the key file content written by EncodePrivateKey.
func ParsePrivateKey(text string) (ed25519.PrivateKey, error) {
	seed, err := hex.DecodeString(strings.TrimSpace(text))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("the signing key file must hold 64 hex characters (a 32-byte seed)")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParsePublicKey reads a public key as 64 lowercase hex characters.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	text = strings.TrimSpace(text)
	if len(text) != PublicKeyHexLen || text != strings.ToLower(text) {
		return nil, fmt.Errorf("a signing public key is %d lowercase hex characters", PublicKeyHexLen)
	}
	raw, err := hex.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("a signing public key is %d lowercase hex characters", PublicKeyHexLen)
	}
	return ed25519.PublicKey(raw), nil
}

// EncodePublicKey is the hex form the scripts embed.
func EncodePublicKey(k ed25519.PublicKey) string { return hex.EncodeToString(k) }

// Sign returns the signature file content for data.
func Sign(k ed25519.PrivateKey, data []byte) string {
	return hex.EncodeToString(ed25519.Sign(k, data)) + "\n"
}

// Verify checks the signature file content against data.
func Verify(k ed25519.PublicKey, data []byte, sigText string) error {
	sigText = strings.TrimSpace(sigText)
	sig, err := hex.DecodeString(sigText)
	if err != nil || len(sigText) != SignatureHexLen {
		return errors.New("the signature is not 128 hex characters")
	}
	if !ed25519.Verify(k, data, sig) {
		return errors.New("the signature does not match")
	}
	return nil
}
