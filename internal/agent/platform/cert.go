package platform

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"strings"
)

// certThumbprint returns the upper-case SHA-1 thumbprint of the first
// certificate in a PEM file. Both Windows (certutil) and macOS (security)
// identify certificates by this value.
func certThumbprint(pemPath string) (string, error) {
	data, err := os.ReadFile(pemPath)
	if err != nil {
		return "", err
	}
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return "", errors.New("no certificate found in " + pemPath)
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "", err
		}
		sum := sha1.Sum(block.Bytes)
		return strings.ToUpper(hex.EncodeToString(sum[:])), nil
	}
}
