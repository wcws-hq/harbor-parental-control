package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	ceremonyTTL = 5 * time.Minute
	ceremonyCap = 1000
	maxLabelLen = 40
	// maxCeremonyBody bounds a credential response (attestation or assertion).
	maxCeremonyBody = 64 << 10
)

// ---------------------------------------------------------------- relying party

// publicBase is the origin (scheme://host[:port]) the app is reached at:
// HARBOR_PUBLIC_URL when set, else derived from the request.
func (s *Server) publicBase(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		if u, err := url.Parse(s.cfg.PublicURL); err == nil && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	host := r.Host
	if s.cfg.TrustProxy {
		if fh := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); fh != "" {
			host = fh
		}
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + host
}

// relyingParty builds the WebAuthn relying party for this request. The RP ID
// is the host of the public URL and the only accepted origin is the public
// origin. Credentials are discoverable and always require user verification.
func (s *Server) relyingParty(r *http.Request) (*webauthn.WebAuthn, error) {
	base := s.publicBase(r)
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return nil, errf(http.StatusBadRequest, "Passkeys are not available on this address.")
	}
	if net.ParseIP(u.Hostname()) != nil {
		return nil, errf(http.StatusBadRequest, "Passkeys need Harbor to be opened by its web address, not an IP address.")
	}
	yes := true
	timeouts := webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL, TimeoutUVD: ceremonyTTL}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:                  u.Hostname(),
		RPDisplayName:         "Harbor",
		RPOrigins:             []string{base},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: &yes,
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeouts, Registration: timeouts},
	})
	if err != nil {
		return nil, errf(http.StatusBadRequest, "Passkeys are not available on this address.")
	}
	return wa, nil
}

// webauthnUser adapts a parent and their stored passkeys to the library.
type webauthnUser struct {
	u     User
	creds []webauthn.Credential
}

func (w *webauthnUser) WebAuthnID() []byte                         { return []byte(w.u.ID) }
func (w *webauthnUser) WebAuthnName() string                       { return w.u.Email }
func (w *webauthnUser) WebAuthnDisplayName() string                { return w.u.Name }
func (w *webauthnUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (s *Server) loadWebAuthnUser(ctx context.Context, u User) (*webauthnUser, error) {
	pks, err := s.store.Passkeys(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	wu := &webauthnUser{u: u, creds: make([]webauthn.Credential, len(pks))}
	for i, p := range pks {
		wu.creds[i] = p.Cred
	}
	return wu, nil
}

// ---------------------------------------------------------------- ceremonies

type ceremony struct {
	kind   string // "register", "login" or "reauth"
	userID string // register and reauth: the parent; login: the parent whose passkeys were offered
	label  string // register only
	email  string // login only: the email it was started for, empty when discoverable
	decoy  bool   // login only: the offered passkeys were a decoy, nothing can be accepted
	data   webauthn.SessionData
	// expires is set by put.
	expires time.Time
}

// ceremonyStore keeps the server half of in-flight WebAuthn ceremonies. It is
// in memory, bounded, and every entry is single use.
type ceremonyStore struct {
	mu sync.Mutex
	m  map[string]ceremony
}

func newCeremonyStore() *ceremonyStore { return &ceremonyStore{m: map[string]ceremony{}} }

func (c *ceremonyStore) put(cer ceremony, now time.Time) string {
	cer.expires = now.Add(ceremonyTTL)
	id := newToken()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= ceremonyCap {
		var oldestKey string
		var oldest time.Time
		for k, v := range c.m {
			if !now.Before(v.expires) {
				delete(c.m, k)
			} else if oldestKey == "" || v.expires.Before(oldest) {
				oldestKey, oldest = k, v.expires
			}
		}
		if len(c.m) >= ceremonyCap {
			delete(c.m, oldestKey)
		}
	}
	c.m[id] = cer
	return id
}

// take removes and returns the ceremony when it exists, has the wanted kind
// and has not expired.
func (c *ceremonyStore) take(id, kind string, now time.Time) (ceremony, bool) {
	c.mu.Lock()
	cer, ok := c.m[id]
	delete(c.m, id)
	c.mu.Unlock()
	if !ok || cer.kind != kind || !now.Before(cer.expires) {
		return ceremony{}, false
	}
	return cer, true
}

func (c *ceremonyStore) sweep(now time.Time) {
	c.mu.Lock()
	for k, v := range c.m {
		if !now.Before(v.expires) {
			delete(c.m, k)
		}
	}
	c.mu.Unlock()
}

// ceremonyRequest is the body of both finish calls.
type ceremonyRequest struct {
	Ceremony   string          `json:"ceremony"`
	Credential json.RawMessage `json:"credential"`
}

// ---------------------------------------------------------------- audit

// record stores an audit entry with the address and user agent of r (nil for
// an event no request caused). A failure to write is logged, never shown.
func (s *Server) record(ctx context.Context, a NewAudit, r *http.Request) {
	a.TS = ms(s.now())
	a.ActorName = cleanLogText(a.ActorName, 120)
	a.Detail = cleanLogText(a.Detail, 120)
	if r != nil {
		a.IP, a.UA = s.clientTag(r)
	}
	if err := s.store.AddAudit(ctx, a); err != nil {
		s.log.Warn("audit log", "kind", a.Kind, "err", err)
	}
}

// audit records what a signed-in or just signed-in parent did.
func (s *Server) audit(r *http.Request, actor User, kind, detail string) {
	s.record(r.Context(), NewAudit{ActorID: actor.ID, ActorName: actor.Name, Kind: kind, Detail: detail}, r)
}

// auditFoldWindow is how long failed sign-ins for unknown emails from one
// address share one audit entry.
const auditFoldWindow = 10 * time.Minute

// recordFolded is record for an event anyone can cause in any number: it adds
// to the entry of the same kind from the same address when that is less than
// auditFoldWindow old, so a flood costs one row per address and window. The
// entry's address is the throttle key (an IPv6 /64), not the exact address.
func (s *Server) recordFolded(ctx context.Context, a NewAudit, r *http.Request) {
	a.TS = ms(s.now())
	a.ActorName = cleanLogText(a.ActorName, 120)
	a.Detail = cleanLogText(a.Detail, 120)
	_, a.UA = s.clientTag(r)
	a.IP = cleanLogText(s.clientIP(r), 45)
	if err := s.store.AddAuditFolded(ctx, a, auditFoldWindow.Milliseconds()); err != nil {
		s.log.Warn("audit log", "kind", a.Kind, "err", err)
	}
}

// ---------------------------------------------------------------- registration

// PasskeyView is the REST shape of a stored passkey.
type PasskeyView struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt"` // 0 = never
	Synced     bool   `json:"synced"`     // the platform backs the passkey up (iCloud, Google)
}

func passkeyView(p storedPasskey) PasskeyView {
	return PasskeyView{ID: p.ID, Label: p.Label, CreatedAt: p.CreatedAt, LastUsedAt: p.LastUsedAt, Synced: p.Cred.Flags.BackupState}
}

func (s *Server) handlePasskeyList(w http.ResponseWriter, r *http.Request, u User) error {
	pks, err := s.store.Passkeys(r.Context(), u.ID)
	if err != nil {
		return err
	}
	out := make([]PasskeyView, len(pks))
	for i, p := range pks {
		out[i] = passkeyView(p)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Label string `json:"label"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	label, ok := cleanText(in.Label, maxLabelLen)
	if !ok {
		return errf(http.StatusBadRequest, "Enter a passkey name of up to %d characters.", maxLabelLen)
	}
	if label == "" {
		label = "Passkey"
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	wu, err := s.loadWebAuthnUser(r.Context(), u)
	if err != nil {
		return err
	}
	if len(wu.creds) >= maxPasskeys {
		return errf(http.StatusConflict, "You can have at most %d passkeys. Remove one first.", maxPasskeys)
	}
	creation, session, err := wa.BeginRegistration(wu, webauthn.WithExclusions(webauthn.Credentials(wu.creds).CredentialDescriptors()))
	if err != nil {
		return fmt.Errorf("begin passkey registration: %w", err)
	}
	id := s.ceremonies.put(ceremony{kind: "register", userID: u.ID, label: label, data: *session}, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"ceremony": id, "options": creation})
	return nil
}

func (s *Server) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request, u User) error {
	var in ceremonyRequest
	if err := decodeJSON(w, r, &in, maxCeremonyBody); err != nil {
		return err
	}
	cer, ok := s.ceremonies.take(in.Ceremony, "register", s.now())
	if !ok || cer.userID != u.ID {
		return errf(http.StatusBadRequest, "That passkey request expired. Try again.")
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(in.Credential)
	if err != nil {
		return errf(http.StatusBadRequest, "That passkey could not be read.")
	}
	wu, err := s.loadWebAuthnUser(r.Context(), u)
	if err != nil {
		return err
	}
	cred, err := wa.CreateCredential(wu, cer.data, parsed)
	if err != nil {
		s.log.Info("passkey registration rejected", "err", err)
		return errf(http.StatusBadRequest, "That passkey could not be verified.")
	}
	id, now := newID(), ms(s.now())
	if err := s.store.AddPasskey(r.Context(), u.ID, id, cer.label, *cred, now); err != nil {
		switch {
		case errors.Is(err, ErrConflict):
			return errf(http.StatusConflict, "That passkey is already registered.")
		case errors.Is(err, errLimit):
			return errf(http.StatusConflict, "You can have at most %d passkeys. Remove one first.", maxPasskeys)
		}
		return err
	}
	s.audit(r, u, "passkey_added", cer.label)
	view := PasskeyView{ID: id, Label: cer.label, CreatedAt: now, Synced: cred.Flags.BackupState}
	state, err := s.store.SignInState(r.Context(), u.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkey": view, "passkeys": state.Passkeys, "passwordLogin": state.PasswordLogin})
	return nil
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request, u User) error {
	label, err := s.store.DeletePasskey(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return errf(http.StatusConflict, "This is your only way to sign in. Turn password sign-in back on or add another passkey first.")
		}
		return err
	}
	s.audit(r, u, "passkey_removed", label)
	writeOK(w)
	return nil
}

// ---------------------------------------------------------------- sign in

const passkeyFailMsg = "That passkey was not accepted."

// tooManyAttempts is the one refusal every sign-in limit gives, so it does not
// show which limit tripped or whether the account exists.
func tooManyAttempts(w http.ResponseWriter, wait time.Duration) error {
	w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
	mins := int((wait + time.Minute - 1) / time.Minute)
	if mins <= 1 {
		return errf(http.StatusTooManyRequests, "Too many failed attempts. Try again in a minute.")
	}
	return errf(http.StatusTooManyRequests, "Too many failed attempts. Try again in %d minutes.", mins)
}

func (s *Server) throttled(w http.ResponseWriter, t *throttle, key string) error {
	if wait, blocked := t.blocked(key, s.now()); blocked {
		return tooManyAttempts(w, wait)
	}
	return nil
}

// decoyUser is a parent with one passkey that does not exist. It is derived
// from the email, so asking twice gives the same answer, and stands in for
// emails that have no passkey so that the sign-in options look the same.
func (s *Server) decoyUser(email string) *webauthnUser {
	mac := hmac.New(sha256.New, s.decoyKey)
	mac.Write([]byte(email))
	sum := mac.Sum(nil)
	return &webauthnUser{
		u: User{ID: hex.EncodeToString(sum[:13]), Name: "Parent", Email: email},
		creds: []webauthn.Credential{{
			ID:        sum,
			Transport: []protocol.AuthenticatorTransport{protocol.Internal, protocol.Hybrid},
		}},
	}
}

// emailLoginUser is the parent whose passkeys an email-scoped sign-in offers,
// and whether they are real. An unknown email and a parent without passkeys
// both get the decoy.
func (s *Server) emailLoginUser(ctx context.Context, email string) (*webauthnUser, bool, error) {
	u, _, _, err := s.store.UserByEmail(ctx, email)
	switch {
	case err == nil:
		wu, err := s.loadWebAuthnUser(ctx, u)
		if err != nil {
			return nil, false, err
		}
		if len(wu.creds) > 0 {
			return wu, true, nil
		}
	case !errors.Is(err, ErrNotFound):
		return nil, false, err
	}
	return s.decoyUser(email), false, nil
}

// handlePasskeyLoginBegin starts a passkey sign-in. Without an email the
// browser offers whatever passkeys it holds for this site (discoverable). With
// one, the options list that parent's passkeys; an email that has none gets a
// decoy list of the same shape after the same amount of work.
func (s *Server) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email string `json:"email"`
	}
	if err := decodeOptionalJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	ip := s.clientIP(r)
	if err := s.throttled(w, s.passkeyThrottle, ip); err != nil {
		return err
	}
	if err := s.throttled(w, s.ceremonyThrottle, ip); err != nil {
		return err
	}
	var email string
	if in.Email != "" {
		var err error
		if email, err = normalizeEmail(in.Email); err != nil {
			return err
		}
		if err := s.throttled(w, s.beginEmailThrottle, email); err != nil {
			return err
		}
		s.beginEmailThrottle.fail(email, s.now())
	}
	s.ceremonyThrottle.fail(ip, s.now())
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	start := time.Now()
	var (
		assertion *protocol.CredentialAssertion
		session   *webauthn.SessionData
		cer       ceremony
	)
	uv := webauthn.WithUserVerification(protocol.VerificationRequired)
	if email == "" {
		cer.kind = "login"
		assertion, session, err = wa.BeginDiscoverableLogin(uv)
	} else {
		wu, real, lerr := s.emailLoginUser(r.Context(), email)
		if lerr != nil {
			return lerr
		}
		cer = ceremony{kind: "login", email: email, decoy: !real}
		if real {
			cer.userID = wu.u.ID
		}
		assertion, session, err = wa.BeginLogin(wu, uv)
	}
	if err != nil {
		return fmt.Errorf("begin passkey login: %w", err)
	}
	cer.data = *session
	if email != "" {
		s.padTo(r.Context(), start, s.signInFloor)
	}
	id := s.ceremonies.put(cer, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"ceremony": id, "options": assertion})
	return nil
}

func (s *Server) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) error {
	ip := s.clientIP(r)
	if err := s.throttled(w, s.passkeyThrottle, ip); err != nil {
		return err
	}
	var in ceremonyRequest
	if err := decodeJSON(w, r, &in, maxCeremonyBody); err != nil {
		return err
	}
	var cer ceremony
	reject := func(status int, msg string) error {
		s.passkeyThrottle.fail(ip, s.now())
		who := cer.email
		if who == "" {
			who = "Unknown"
		}
		s.record(r.Context(), NewAudit{ActorID: cer.userID, ActorName: who, Kind: "login_failed", Detail: "passkey"}, r)
		return errf(status, "%s", msg)
	}
	cer, ok := s.ceremonies.take(in.Ceremony, "login", s.now())
	if !ok {
		return reject(http.StatusBadRequest, "That sign-in request expired. Try again.")
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Credential)
	if err != nil {
		return reject(http.StatusBadRequest, "That passkey could not be read.")
	}
	if cer.decoy {
		return reject(http.StatusUnauthorized, passkeyFailMsg)
	}
	var (
		found *webauthnUser
		cred  *webauthn.Credential
	)
	if cer.userID != "" {
		u, uerr := s.store.UserByID(r.Context(), cer.userID)
		if uerr == nil {
			found, uerr = s.loadWebAuthnUser(r.Context(), u)
		}
		if uerr != nil {
			return reject(http.StatusUnauthorized, passkeyFailMsg)
		}
		cred, err = wa.ValidateLogin(found, cer.data, parsed)
	} else {
		_, cred, err = wa.ValidatePasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
			u, err := s.store.UserByID(r.Context(), string(userHandle))
			if err != nil {
				return nil, err
			}
			if found, err = s.loadWebAuthnUser(r.Context(), u); err != nil {
				return nil, err
			}
			return found, nil
		}, cer.data, parsed)
	}
	if err != nil || found == nil {
		s.log.Info("passkey sign-in rejected", "err", err)
		return reject(http.StatusUnauthorized, passkeyFailMsg)
	}
	if cred.Authenticator.CloneWarning {
		s.log.Warn("passkey sign-in refused: signature counter went backwards", "user", found.u.ID)
		return reject(http.StatusUnauthorized, passkeyFailMsg)
	}
	if err := s.store.TouchPasskey(r.Context(), *cred, ms(s.now())); err != nil {
		return err
	}
	s.passkeyThrottle.reset(ip)
	s.guard.clearEmail(r.Context(), found.u.Email, s.now())
	if err := s.startSession(w, r, found.u); err != nil {
		return err
	}
	s.audit(r, found.u, "login", "passkey")
	writeJSON(w, http.StatusOK, map[string]any{"user": found.u})
	return nil
}

// ---------------------------------------------------------------- password sign-in switch

func (s *Server) handlePasswordLogin(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Enabled  bool   `json:"enabled"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	var hash string
	if in.Enabled {
		// Turning password sign-in on sets a new way in, so it needs a fresh confirmation.
		if err := s.requireFresh(r, u); err != nil {
			return err
		}
		if err := checkPassword(in.Password); err != nil {
			return err
		}
		var err error
		if hash, err = hashPasswordLimited(r.Context(), in.Password); err != nil {
			return err
		}
	}
	if err := s.store.SetPasswordLogin(r.Context(), u.ID, in.Enabled, hash); err != nil {
		if errors.Is(err, ErrConflict) {
			return errf(http.StatusConflict, "Add a passkey first. Password sign-in can only be turned off once you have one.")
		}
		return err
	}
	if in.Enabled {
		// A new password ends every session, then this browser gets a fresh one.
		if err := s.store.DeleteSessions(r.Context(), u.ID); err != nil {
			return err
		}
		if err := s.startSession(w, r, u); err != nil {
			return err
		}
	}
	s.audit(r, u, "password_login", map[bool]string{true: "on", false: "off"}[in.Enabled])
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "passwordLogin": in.Enabled})
	return nil
}
