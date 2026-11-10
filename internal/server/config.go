package server

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // IANA zones even on hosts without a zoneinfo database

	"harbor/internal/push"
)

// validHeaderName reports whether s is a plain HTTP header name: letters,
// digits and hyphens.
func validHeaderName(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return s != ""
}

// Config is the server configuration. All fields come from environment
// variables, see ConfigFromEnv.
type Config struct {
	Addr         string // HARBOR_ADDR
	DBPath       string // HARBOR_DB
	PublicURL    string // HARBOR_PUBLIC_URL, no trailing slash
	DownloadsDir string // HARBOR_DOWNLOADS
	TZ           string // HARBOR_TZ, default zone for new installs
	SESFrom      string // SES_FROM, sender address; empty = emails are only logged
	VAPIDSubject string // HARBOR_VAPID_SUBJECT
	TrustProxy   bool   // HARBOR_TRUST_PROXY: honour X-Forwarded-* headers
	// ClientIPHeader is HARBOR_CLIENT_IP_HEADER, the request header a trusted
	// proxy fills with the visitor's address (CF-Connecting-IP behind
	// Cloudflare). It is only read when TrustProxy is set.
	ClientIPHeader string
	// PushHosts is HARBOR_PUSH_HOSTS, a comma separated list of host names
	// (and their subdomains) allowed as Web Push endpoints on top of the
	// built-in push services.
	PushHosts []string
	// SetupToken is HARBOR_SETUP_TOKEN. When set, creating the first parent
	// requires it.
	SetupToken string
	// SigningPubKey is the Ed25519 public key (64 lowercase hex characters) that
	// signs the installer archives, from HARBOR_SIGNING_PUBKEY or the file named
	// by HARBOR_SIGNING_PUBKEY_FILE. Empty means the install scripts check only
	// the archive hash.
	SigningPubKey string
}

// ConfigFromEnv builds a Config using getenv (os.Getenv in production).
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	c := Config{
		Addr:         strings.TrimSpace(getenv("HARBOR_ADDR")),
		DBPath:       strings.TrimSpace(getenv("HARBOR_DB")),
		PublicURL:    strings.TrimRight(strings.TrimSpace(getenv("HARBOR_PUBLIC_URL")), "/"),
		DownloadsDir: strings.TrimSpace(getenv("HARBOR_DOWNLOADS")),
		TZ:           strings.TrimSpace(getenv("HARBOR_TZ")),
		SESFrom:      strings.TrimSpace(getenv("SES_FROM")),
		VAPIDSubject: strings.TrimSpace(getenv("HARBOR_VAPID_SUBJECT")),
		SetupToken:   strings.TrimSpace(getenv("HARBOR_SETUP_TOKEN")),
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.DBPath == "" {
		c.DBPath = "./harbor.db"
	}
	if c.TZ == "" {
		c.TZ = "UTC"
	}
	if v := strings.TrimSpace(getenv("HARBOR_TRUST_PROXY")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("HARBOR_TRUST_PROXY must be true or false, got %q", v)
		}
		c.TrustProxy = b
	}
	if v := strings.TrimSpace(getenv("HARBOR_CLIENT_IP_HEADER")); v != "" {
		if !validHeaderName(v) {
			return c, fmt.Errorf("HARBOR_CLIENT_IP_HEADER %q is not a valid header name", v)
		}
		c.ClientIPHeader = http.CanonicalHeaderKey(v)
	}
	for _, h := range strings.Split(getenv("HARBOR_PUSH_HOSTS"), ",") {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if !push.ValidHostSuffix(h) {
			return c, fmt.Errorf("HARBOR_PUSH_HOSTS entry %q is not a host name", h)
		}
		c.PushHosts = append(c.PushHosts, h)
	}
	if _, err := time.LoadLocation(c.TZ); err != nil {
		return c, fmt.Errorf("HARBOR_TZ %q is not a known time zone", c.TZ)
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return c, fmt.Errorf("HARBOR_PUBLIC_URL %q must be an http(s) URL", c.PublicURL)
		}
	}
	key, err := signingPubKeyFromEnv(getenv)
	if err != nil {
		return c, err
	}
	c.SigningPubKey = key
	return c, nil
}
