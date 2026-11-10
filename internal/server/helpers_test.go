package server

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"time"
)

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// newClientFor returns a fresh cookie-less HTTP client for a second browser.
func newClientFor(*env) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}
}
