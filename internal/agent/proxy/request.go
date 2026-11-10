package proxy

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"harbor/internal/agent/blockpage"
	"harbor/internal/policy"
	"harbor/internal/proto"
)

const (
	blockEventTTL = 30 * time.Second
	// handshakeEventTTL limits reports of a browser rejecting the block page to one per host per 10 minutes.
	handshakeEventTTL = 10 * time.Minute
	searchEventTTL    = 3 * time.Second
	alertEventTTL     = time.Minute
)

// reqInfo travels with a request from the decision to the reverse proxy.
type reqInfo struct {
	scheme   string
	target   string // host:port to dial
	host     string // normalized request host, for events
	user     string
	monitor  bool // a monitored user is acting; events are recorded
	kind     policy.Kind
	rawQuery *string // safe search rewrite of the query, when set
	fullURL  string  // URL for the log, with the original query
	profile  string  // child's name, for error pages
}

type reqKey struct{}

func infoOf(ctx context.Context) *reqInfo {
	i, _ := ctx.Value(reqKey{}).(*reqInfo)
	return i
}

// servePlain handles a non-CONNECT request on the proxy port: plain HTTP in
// absolute form.
func (s *Server) servePlain(w http.ResponseWriter, r *http.Request) {
	if !r.URL.IsAbs() || r.URL.Host == "" {
		http.Error(w, "Harbor filtering proxy. Not a website.", http.StatusBadRequest)
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "unsupported scheme", http.StatusBadRequest)
		return
	}
	host, port, ok := splitHost(r.URL.Host, "80")
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if s.isSelf(host, port) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.handle(w, r, "http", host, port)
}

// serveMITM handles a request that arrived inside a decrypted tunnel.
func (s *Server) serveMITM(w http.ResponseWriter, r *http.Request) {
	mc, _ := r.Context().Value(mitmKey{}).(*mitmConn)
	if mc == nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.handle(w, r, "https", mc.host, mc.port)
}

// handle decides what to do with one request. scheme, dialHost and dialPort
// say where the request will be sent; the Host header is checked separately
// so a tunnel opened to an allowed host cannot be used to reach a blocked one.
func (s *Server) handle(w http.ResponseWriter, r *http.Request, scheme, dialHost, dialPort string) {
	a := s.actor()
	reqHost := dialHost
	if h, _, ok := splitHost(requestAuthority(r), dialPort); ok {
		reqHost = h
	}
	info := &reqInfo{
		scheme: scheme, target: net.JoinHostPort(dialHost, dialPort), host: reqHost,
		user: a.user, monitor: a.prof != nil, kind: requestKind(r),
	}
	if a.prof == nil && (reqHost == helpHost || dialHost == helpHost) {
		// reserved: no page without a child to show it to, and never a real site
		http.Error(w, "not available", http.StatusNotFound)
		return
	}
	if a.prof == nil {
		s.forward(w, r, info)
		return
	}
	info.profile = a.prof.Name
	if reqHost == helpHost || dialHost == helpHost {
		s.help(w, r, a)
		return
	}
	if strings.HasPrefix(r.URL.Path, proto.BlockPathPrefix) {
		s.local(w, r, a, reqHost)
		return
	}

	u := requestURL(r, scheme)
	info.fullURL = u.String()
	dec := s.decide(a, reqHost, info.kind)
	if reqHost != dialHost {
		dec = strictest(dec, s.decide(a, dialHost, info.kind))
	}
	if dec.Action != policy.Allow {
		s.block(w, r, a, info, dec, u)
		return
	}

	if (info.kind == policy.Navigation || info.kind == policy.Frame) && r.Method == http.MethodGet {
		if blocked := s.searchChecks(a, info, u); blocked != "" {
			s.blockKeyword(w, r, a, info, u, blocked)
			return
		}
	}
	s.forward(w, r, info)
}

func requestAuthority(r *http.Request) string {
	if r.URL.IsAbs() && r.URL.Host != "" {
		return r.URL.Host
	}
	return r.Host
}

// requestURL rebuilds the absolute URL of a request without credentials or
// fragment.
func requestURL(r *http.Request, scheme string) *url.URL {
	u := *r.URL
	u.Scheme = scheme
	u.Host = requestAuthority(r)
	u.User = nil
	u.Fragment = ""
	u.RawFragment = ""
	u.Opaque = ""
	return &u
}

// searchChecks logs a search, raises keyword alerts, plans the safe search
// rewrite and returns the blocked keyword, if any.
func (s *Server) searchChecks(a actor, info *reqInfo, u *url.URL) string {
	engine, query, ok := policy.ExtractSearch(u)
	if ok {
		if s.allow("search|"+a.user+"|"+u.String(), searchEventTTL) {
			s.cfg.Events.Emit(proto.KindSearch, a.user, proto.SearchData{Engine: engine, Query: query, URL: u.String()})
		}
		for _, k := range policy.MatchKeywords(query, a.prof.AlertKeywords) {
			if s.allow("alert|search|"+a.user+"|"+k, alertEventTTL) {
				s.cfg.Events.Emit(proto.KindAlert, a.user, proto.AlertData{Reason: "keyword", Term: k, Source: "search", Detail: query})
			}
		}
		if hits := policy.MatchKeywords(query, a.prof.BlockKeywords); len(hits) > 0 {
			return hits[0]
		}
	}
	if a.prof.SafeSearch {
		if safe, changed := policy.ApplySafeSearch(u); changed {
			q := safe.RawQuery
			info.rawQuery = &q
		}
	}
	return ""
}

// ------------------------------------------------------------------ blocking

func (s *Server) emitBlock(user, host, fullURL string, d policy.Decision, askable bool) {
	if !s.allow("block|"+user+"|"+host+"|"+d.Reason, blockEventTTL) {
		return
	}
	detail := d.Category
	s.cfg.Events.Emit(proto.KindBlock, user, proto.BlockData{Host: host, URL: fullURL, Reason: d.Reason, Detail: detail, Askable: askable})
}

func (s *Server) block(w http.ResponseWriter, r *http.Request, a actor, info *reqInfo, d policy.Decision, u *url.URL) {
	askable := d.Action == policy.Ask
	s.emitBlock(a.user, info.host, u.String(), d, askable)
	if info.kind != policy.Navigation {
		writeBlockText(w, r)
		return
	}
	v := blockpage.Blocked
	if d.Reason == "ip-address" {
		v = blockpage.Address
	}
	if askable {
		v = blockpage.Ask
	}
	writeBlockPage(w, r, blockpage.Data{Variant: v, Host: info.host, URL: u.String(), Name: a.prof.Name, Detail: categoryLabel(d.Category)})
}

func (s *Server) blockKeyword(w http.ResponseWriter, r *http.Request, a actor, info *reqInfo, u *url.URL, keyword string) {
	s.emitBlock(a.user, info.host, u.String(), policy.Decision{Action: policy.Block, Reason: "keyword", Category: keyword}, false)
	// the page must not echo the search, so it gets the address without its query
	bare := *u
	bare.RawQuery = ""
	writeBlockPage(w, r, blockpage.Data{Variant: blockpage.Keyword, Host: info.host, URL: bare.String(), Name: a.prof.Name})
}

func setPageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
}

func writeBlockPage(w http.ResponseWriter, r *http.Request, d blockpage.Data) {
	body := blockpage.Render(d)
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(blockStatus(d.Variant))
	if r.Method != http.MethodHead {
		w.Write(body)
	}
}

func blockStatus(v blockpage.Variant) int {
	if v == blockpage.Unreachable {
		return http.StatusBadGateway
	}
	return http.StatusForbidden
}

func writeBlockText(w http.ResponseWriter, r *http.Request) {
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	if r.Method != http.MethodHead {
		w.Write([]byte("Blocked by Harbor.\n"))
	}
}

// ------------------------------------------------------------------ forwarding

func (s *Server) forward(w http.ResponseWriter, r *http.Request, info *reqInfo) {
	s.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), reqKey{}, info)))
}

// rewrite points the outgoing request at the real server.
func (s *Server) rewrite(pr *httputil.ProxyRequest) {
	info := infoOf(pr.In.Context())
	out := pr.Out
	out.URL.Scheme = info.scheme
	out.URL.Host = info.target
	out.URL.User = nil
	out.Host = requestAuthority(pr.In)
	for k := range out.Header {
		if len(k) >= 6 && strings.EqualFold(k[:6], "Proxy-") {
			out.Header.Del(k)
		}
	}
	if info.rawQuery != nil {
		out.URL.RawQuery = *info.rawQuery
	}
	if info.monitor && info.kind == policy.Navigation {
		// Let the transport negotiate gzip itself: it then decodes the body,
		// which is what the title reader needs.
		out.Header.Del("Accept-Encoding")
	}
}

// modifyResponse records page navigations. For HTML pages the event waits for
// the title, which is read from a copy of the first part of the body.
func (s *Server) modifyResponse(resp *http.Response) error {
	info := infoOf(resp.Request.Context())
	if info == nil || !info.monitor || info.kind != policy.Navigation {
		return nil
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 || resp.StatusCode == http.StatusSwitchingProtocols {
		return nil
	}
	isHTML := strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")
	if isHTML && resp.Header.Get("Content-Encoding") == "" && resp.Body != nil && resp.Request.Method != http.MethodHead {
		s.noteSite(info, "")
		resp.Body = newTitleTee(resp.Body, func(title string) { s.recordNavigation(info, title) })
		return nil
	}
	s.recordNavigation(info, "")
	return nil
}

func (s *Server) recordNavigation(info *reqInfo, title string) {
	s.cfg.Events.Emit(proto.KindWeb, info.user, proto.WebData{Host: info.host, URL: info.fullURL, Title: title, Decrypted: true})
	if title != "" {
		s.noteSite(info, title)
	} else {
		s.noteSite(info, "")
	}
}

func (s *Server) noteSite(info *reqInfo, title string) {
	if s.cfg.OnSite != nil {
		s.cfg.OnSite(proto.SiteInfo{Host: info.host, URL: info.fullURL, Title: title, TS: s.now().UnixMilli()})
	}
}

// proxyError answers when the upstream could not be reached.
func (s *Server) proxyError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return // the client went away
	}
	info := infoOf(r.Context())
	host := ""
	if info != nil {
		host = info.host
	}
	name := ""
	if info != nil {
		name = info.profile
	}
	if info != nil && info.monitor && info.kind == policy.Navigation {
		writeBlockPage(w, r, blockpage.Data{
			Variant: blockpage.Unreachable, Host: host, URL: requestURL(r, info.scheme).String(), Name: name, Detail: errText(err),
		})
		return
	}
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	w.Write([]byte("Could not reach the site.\n"))
}

// errText is a short plain-language reason for an upstream failure.
func errText(err error) string {
	var dns *net.DNSError
	var cert x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &dns):
		return "The address could not be found."
	case errors.Is(err, syscall.ECONNREFUSED):
		return "The site refused the connection."
	case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return "The connection timed out."
	case errors.As(err, &cert), errors.As(err, &host), errors.As(err, &invalid):
		return "The site's security certificate could not be verified."
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "The connection timed out."
	}
	return "The site did not answer."
}
