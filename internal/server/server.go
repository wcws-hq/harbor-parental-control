// Package server is the Harbor server: the phone REST + SSE API, the agent
// WebSocket hub, the policy compiler and the background jobs.
package server

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"harbor/internal/mail"
	"harbor/internal/push"
	"harbor/web"
)

// pusher is the part of push.Sender the server uses.
type pusher interface {
	Send(ctx context.Context, sub push.Subscription, p push.Payload) error
}

// Options replaces production collaborators, mainly for tests.
type Options struct {
	Mail           mail.Sender
	MailConfigured bool
	Pusher         pusher
	// Fetch downloads and parses a block list. Defaults to a fetcher that
	// refuses private and loopback addresses.
	Fetch func(ctx context.Context, url string) ([]string, error)
	Now   func() time.Time
	Web   fs.FS
}

// Server wires the store, the agent hub, the SSE broker and the HTTP handlers.
type Server struct {
	cfg   Config
	log   *slog.Logger
	store *Store
	hub   *hub
	sse   *broker

	// guard limits password sign-in. passkeyThrottle counts failed passkey
	// sign-ins, ceremonyThrottle counts started ones, inviteThrottle counts
	// unknown invitation tokens; all per address. identifyIPThrottle and
	// identifyEmailThrottle count the email step and beginEmailThrottle the
	// email-scoped passkey starts, per address and per email.
	guard                 *loginGuard
	pairThrottle          *throttle
	passkeyThrottle       *throttle
	ceremonyThrottle      *throttle
	inviteThrottle        *throttle
	identifyIPThrottle    *throttle
	identifyEmailThrottle *throttle
	beginEmailThrottle    *throttle
	setupThrottle         *throttle // wrong setup tokens, per address
	ceremonies            *ceremonyStore
	decoyKey              []byte // derives the passkey options shown for emails that have none
	signInFloor           time.Duration

	mail           mail.Sender
	mailConfigured bool
	pusher         pusher
	fetch          func(ctx context.Context, url string) ([]string, error)
	now            func() time.Time
	web            fs.FS

	lists     *listCache
	packs     *packCache
	importing importingSet
	sums      sumCache
	screens   *screenStore
	tamper    *tamperLimiter
	limits    *dailyNotices

	vapidPublic string // Web Push application server key handed to browsers

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	handler http.Handler
}

// New opens the database, applies migrations and prepares all handlers. It
// starts no goroutines; call Run to serve and to start the background jobs.
func New(ctx context.Context, cfg Config, log *slog.Logger, opts Options) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	store, err := openStore(ctx, cfg.DBPath)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:              cfg,
		log:              log,
		store:            store,
		hub:              newHub(),
		sse:              newBroker(),
		pairThrottle:     newThrottle(10, 10*time.Minute, 10*time.Minute),
		passkeyThrottle:  newThrottle(5, 15*time.Minute, 15*time.Minute),
		ceremonyThrottle: newThrottle(30, 5*time.Minute, 5*time.Minute),
		inviteThrottle:   newThrottle(20, 10*time.Minute, 10*time.Minute),
		// The email step: 20 a minute per address, 30 per five minutes per email.
		identifyIPThrottle:    newThrottle(20, time.Minute, 2*time.Minute),
		identifyEmailThrottle: newThrottle(30, 5*time.Minute, 5*time.Minute),
		beginEmailThrottle:    newThrottle(30, 5*time.Minute, 5*time.Minute),
		setupThrottle:         newThrottle(5, 10*time.Minute, 10*time.Minute),
		ceremonies:            newCeremonyStore(),
		decoyKey:              newKey(),
		signInFloor:           signInFloor,
		fetch:                 opts.Fetch,
		now:                   opts.Now,
		web:                   opts.Web,
		screens:               newScreenStore(),
		tamper:                newTamperLimiter(),
		limits:                newDailyNotices(),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.lists = newListCache(store)
	s.packs = newPackCache(store)
	if s.now == nil {
		s.now = time.Now
	}
	if s.fetch == nil {
		s.fetch = guardedFetch
	}
	if s.web == nil {
		s.web = web.FS()
	}
	if s.guard, err = newLoginGuard(ctx, store, log, s.now()); err != nil {
		store.Close()
		return nil, err
	}
	// The dummy hash is computed now, not on the first unknown email, so that
	// request does not take longer than the ones after it.
	dummyHash()
	if err := store.initSettings(ctx, cfg.TZ); err != nil {
		store.Close()
		return nil, err
	}
	if err := s.initKeywordPacks(ctx); err != nil {
		store.Close()
		return nil, err
	}
	if n, err := store.UserCount(ctx); err == nil && n == 0 && cfg.SetupToken == "" {
		log.Warn("no parent exists yet and HARBOR_SETUP_TOKEN is not set: whoever reaches this server first can create the parent account")
	}
	if cfg.ClientIPHeader != "" && !cfg.TrustProxy {
		log.Warn("HARBOR_CLIENT_IP_HEADER is ignored because HARBOR_TRUST_PROXY is not true: sign-in limits will see the proxy's address")
	}

	keys, err := store.VAPID(ctx, func() (string, string, error) {
		k, err := push.GenerateKeys()
		return k.Public, k.Private, err
	})
	if err != nil {
		store.Close()
		return nil, err
	}
	s.vapidPublic = keys.Public
	s.pusher = opts.Pusher
	if s.pusher == nil {
		s.pusher = &webPusher{keys: push.Keys{Public: keys.Public, Private: keys.Private}, subject: s.vapidSubject, hosts: cfg.PushHosts}
	}

	s.mail, s.mailConfigured = opts.Mail, opts.MailConfigured
	if s.mail == nil {
		if cfg.SESFrom != "" {
			s.mail, err = mail.NewSES(ctx, cfg.SESFrom)
			if err != nil {
				store.Close()
				return nil, err
			}
			s.mailConfigured = true
		} else {
			s.mail = mail.NewLog(log)
		}
	}

	s.handler = s.buildHandler()
	return s, nil
}

// Handler is the full HTTP handler (API, agent endpoints, static app).
func (s *Server) Handler() http.Handler { return s.handler }

// Close stops background work, closes agent sockets and the database.
func (s *Server) Close() error {
	s.cancel()
	s.hub.closeAll()
	s.wg.Wait()
	return s.store.Close()
}

// Run serves HTTP on cfg.Addr and runs the background jobs until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	s.startBackground()
	s.log.Info("harbor server listening", "addr", ln.Addr().String(), "publicUrl", s.cfg.PublicURL)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	s.log.Info("shutting down")
	s.cancel() // ends SSE streams and background loops
	s.hub.closeAll()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------- handler wiring

type (
	openFunc  func(w http.ResponseWriter, r *http.Request) error
	authFunc  func(w http.ResponseWriter, r *http.Request, u User) error
	agentFunc func(w http.ResponseWriter, r *http.Request, d *Device) error
)

func (s *Server) respondErr(w http.ResponseWriter, r *http.Request, err error) {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		body := map[string]string{"error": ae.msg}
		if ae.code != "" {
			body["code"] = ae.code
		}
		writeJSON(w, ae.status, body)
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": errNotFound.msg})
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "That conflicts with the current state."})
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// client went away
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Something went wrong on the server."})
	}
}

func (s *Server) open(h openFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.respondErr(w, r, err)
		}
	}
}

func (s *Server) authed(h authFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _, err := s.sessionUser(w, r)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				err = errUnauthorized
			}
			s.respondErr(w, r, err)
			return
		}
		if err := h(w, r, u); err != nil {
			s.respondErr(w, r, err)
		}
	}
}

func (s *Server) agentAuthed(h agentFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := s.authAgent(r)
		if err != nil {
			s.respondErr(w, r, err)
			return
		}
		if err := h(w, r, d); err != nil {
			s.respondErr(w, r, err)
		}
	}
}

// authAgent resolves "Authorization: Bearer <token>" to a device.
func (s *Server) authAgent(r *http.Request) (*Device, error) {
	h := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || token == "" {
		return nil, errUnauthorized
	}
	d, err := s.store.DeviceByTokenHash(r.Context(), hashToken(strings.TrimSpace(token)))
	if errors.Is(err, ErrNotFound) {
		return nil, errUnauthorized
	}
	return d, err
}

func (s *Server) buildHandler() http.Handler {
	mux := http.NewServeMux()

	// session and accounts
	mux.HandleFunc("GET /api/session", s.open(s.handleSession))
	mux.HandleFunc("POST /api/setup", s.open(s.handleSetup))
	mux.HandleFunc("POST /api/login/identify", s.open(s.handleIdentify))
	mux.HandleFunc("POST /api/login", s.open(s.handleLogin))
	mux.HandleFunc("POST /api/logout", s.open(s.handleLogout))
	mux.HandleFunc("GET /api/users", s.authed(s.handleUsers))
	mux.HandleFunc("POST /api/users", s.fresh(s.handleCreateUser))
	mux.HandleFunc("DELETE /api/users/{id}", s.fresh(s.handleDeleteUser))
	mux.HandleFunc("POST /api/password", s.authed(s.handlePassword))
	mux.HandleFunc("POST /api/users/{id}/reset-login", s.fresh(s.handleResetLogin))
	mux.HandleFunc("PUT /api/account/password-login", s.authed(s.handlePasswordLogin))
	mux.HandleFunc("GET /api/audit", s.authed(s.handleAudit))
	mux.HandleFunc("GET /api/sessions", s.authed(s.handleSessions))
	mux.HandleFunc("DELETE /api/sessions/{id}", s.authed(s.handleRevokeSession))
	mux.HandleFunc("POST /api/sessions/sign-out-everywhere", s.fresh(s.handleSignOutEverywhere))
	mux.HandleFunc("POST /api/reauth", s.authed(s.handleReauth))
	mux.HandleFunc("POST /api/reauth/passkey/begin", s.authed(s.handleReauthPasskeyBegin))
	mux.HandleFunc("POST /api/reauth/passkey/finish", s.authed(s.handleReauthPasskeyFinish))

	// passkeys and parent invitations
	mux.HandleFunc("GET /api/passkeys", s.authed(s.handlePasskeyList))
	mux.HandleFunc("POST /api/passkeys/register/begin", s.authed(s.handlePasskeyRegisterBegin))
	mux.HandleFunc("POST /api/passkeys/register/finish", s.authed(s.handlePasskeyRegisterFinish))
	mux.HandleFunc("DELETE /api/passkeys/{id}", s.fresh(s.handlePasskeyDelete))
	mux.HandleFunc("POST /api/login/passkey/begin", s.open(s.handlePasskeyLoginBegin))
	mux.HandleFunc("POST /api/login/passkey/finish", s.open(s.handlePasskeyLoginFinish))
	mux.HandleFunc("POST /api/invites", s.fresh(s.handleCreateInvite))
	mux.HandleFunc("GET /api/invites/{token}", s.open(s.handleInviteInfo))
	mux.HandleFunc("POST /api/invites/{token}/accept", s.open(s.handleInviteAccept))

	// overview and live stream
	mux.HandleFunc("GET /api/overview", s.authed(s.handleOverview))
	mux.HandleFunc("GET /api/stream", s.authed(s.handleStream))

	// profiles
	mux.HandleFunc("GET /api/profiles", s.authed(s.handleProfiles))
	mux.HandleFunc("POST /api/profiles", s.authed(s.handleCreateProfile))
	mux.HandleFunc("GET /api/profiles/{id}", s.authed(s.handleProfile))
	mux.HandleFunc("PUT /api/profiles/{id}", s.authed(s.handleUpdateProfile))
	mux.HandleFunc("DELETE /api/profiles/{id}", s.authed(s.handleDeleteProfile))
	mux.HandleFunc("POST /api/profiles/{id}/lock", s.authed(s.handleLock))
	mux.HandleFunc("POST /api/profiles/{id}/bonus", s.authed(s.handleBonus))
	mux.HandleFunc("POST /api/profiles/{id}/message", s.authed(s.handleMessage))
	mux.HandleFunc("POST /api/profiles/{id}/grants", s.authed(s.handleAddGrant))
	mux.HandleFunc("DELETE /api/profiles/{id}/grants/{host}", s.authed(s.handleDeleteGrant))

	// devices
	mux.HandleFunc("GET /api/devices", s.authed(s.handleDevices))
	mux.HandleFunc("PATCH /api/devices/{id}", s.authed(s.handleRenameDevice))
	mux.HandleFunc("DELETE /api/devices/{id}", s.authed(s.handleDeleteDevice))
	mux.HandleFunc("PUT /api/devices/{id}/accounts/{user}", s.authed(s.handleSetAccount))
	mux.HandleFunc("POST /api/pairing", s.authed(s.handlePairing))
	mux.HandleFunc("POST /api/devices/{id}/screen", s.authed(s.handleScreen))
	mux.HandleFunc("GET /api/devices/{id}/screen.jpg", s.authed(s.handleScreenJPG))

	// permission requests
	mux.HandleFunc("GET /api/requests", s.authed(s.handleRequests))
	mux.HandleFunc("POST /api/requests/{id}/decide", s.authed(s.handleDecide))

	// activity and reports
	mux.HandleFunc("GET /api/events", s.authed(s.handleEvents))
	mux.HandleFunc("GET /api/stats", s.authed(s.handleStats))
	mux.HandleFunc("GET /api/report", s.authed(s.handleReport))
	mux.HandleFunc("GET /api/report.html", s.authed(s.handleReportHTML))
	mux.HandleFunc("POST /api/report/send", s.authed(s.handleReportSend))

	// categories
	mux.HandleFunc("GET /api/categories", s.authed(s.handleCategories))
	mux.HandleFunc("GET /api/categories/presets", s.authed(s.handlePresets))
	mux.HandleFunc("POST /api/categories/{name}/import", s.authed(s.handleImportCategory))
	mux.HandleFunc("POST /api/categories/{name}/reset", s.authed(s.handleResetCategory))

	// keyword packs
	mux.HandleFunc("GET /api/keyword-packs", s.authed(s.handleKeywordPacks))
	mux.HandleFunc("PUT /api/keyword-packs/{id}", s.authed(s.handleUpdateKeywordPack))
	mux.HandleFunc("POST /api/keyword-packs/{id}/reset", s.authed(s.handleResetKeywordPack))

	// settings and notifications
	mux.HandleFunc("GET /api/settings", s.authed(s.handleSettings))
	mux.HandleFunc("PUT /api/settings", s.authed(s.handleUpdateSettings))
	mux.HandleFunc("GET /api/push/key", s.authed(s.handlePushKey))
	mux.HandleFunc("POST /api/push/subscribe", s.authed(s.handlePushSubscribe))
	mux.HandleFunc("DELETE /api/push/subscribe", s.authed(s.handlePushUnsubscribe))
	mux.HandleFunc("POST /api/push/test", s.authed(s.handlePushTest))

	// agent
	mux.HandleFunc("GET /api/install/{os}", s.handleInstall)
	mux.HandleFunc("POST /api/agent/pair", s.open(s.handleAgentPair))
	mux.HandleFunc("GET /api/agent/ws", s.handleAgentWS)
	mux.HandleFunc("GET /api/agent/policy", s.agentAuthed(s.handleAgentPolicy))
	mux.HandleFunc("GET /api/agent/lists/{category}", s.agentAuthed(s.handleAgentList))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Unknown API endpoint."})
	})
	mux.Handle("GET /downloads/", s.downloadsHandler())
	mux.Handle("HEAD /downloads/", s.downloadsHandler())
	mux.Handle("/", s.staticHandler())

	return s.withGuards(mux)
}

// withGuards adds security headers to every response and the Origin check to
// state-changing phone API calls (agent endpoints are exempt: they are not browsers).
func (s *Server) withGuards(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/api/agent/") && !s.originOK(r) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cross-site requests are not allowed."})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) spawn(f func()) { s.wg.Go(f) }
