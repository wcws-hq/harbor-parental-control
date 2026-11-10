package platform

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"

	"harbor/internal/agent/pki"
)

// harborRoot is a trusted certificate that carries Harbor's root name.
type harborRoot struct {
	thumb string // upper-case SHA-1, the form certutil and security use
	der   []byte
}

// derThumbprint is the upper-case SHA-1 of a DER certificate.
func derThumbprint(der []byte) string {
	sum := sha1.Sum(der)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// harborRootFromDER returns the certificate when it carries Harbor's root name.
func harborRootFromDER(der []byte) (harborRoot, bool) {
	cert, err := x509.ParseCertificate(der)
	if err != nil || cert.Subject.CommonName != pki.CommonName {
		return harborRoot{}, false
	}
	return harborRoot{thumb: derThumbprint(der), der: der}, true
}

// harborRootsFromPEM picks the certificates with Harbor's root name out of a
// PEM bundle such as the output of `security find-certificate -p`.
func harborRootsFromPEM(data []byte) []harborRoot {
	var out []harborRoot
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return out
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if r, ok := harborRootFromDER(block.Bytes); ok {
			out = append(out, r)
		}
	}
}

// supersededRoots returns the roots, among every trusted root named like
// Harbor's, other than the one with thumbprint current (all of them when
// current is empty). They are older Harbor roots, after a rotation or a lost
// key, and must not stay trusted: a root whose key may have been copied is a
// standing way to intercept HTTPS.
func supersededRoots(trusted []harborRoot, current string) []harborRoot {
	var out []harborRoot
	seen := map[string]bool{}
	for _, r := range trusted {
		if r.thumb != strings.ToUpper(current) && !seen[r.thumb] {
			seen[r.thumb] = true
			out = append(out, r)
		}
	}
	return out
}
