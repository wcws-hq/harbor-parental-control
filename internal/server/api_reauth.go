package server

import (
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Some actions create a way back into the account or take it over: turning
// password sign-in on, inviting a parent, resetting someone's sign-in, removing
// a parent or a passkey, signing out everywhere. A stolen session must not be
// able to do them quietly, so they need an authentication that is at most
// reauthWindow old: signing in counts, and so does entering the password again
// (POST /api/reauth) or using a passkey (POST /api/reauth/passkey/*). The
// answer to a stale session is 403 with code "reauth_required".

// fresh is authed for an action that needs a recent authentication.
func (s *Server) fresh(h authFunc) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u User) error {
		if err := s.requireFresh(r, u); err != nil {
			return err
		}
		return h(w, r, u)
	})
}

// requireFresh returns errReauth unless the session of r authenticated within
// reauthWindow. A parent who has neither a password nor a passkey has nothing to
// confirm with, and the session is then all there is.
func (s *Server) requireFresh(r *http.Request, u User) error {
	at, err := s.store.SessionReauthAt(r.Context(), s.sessionHash(r))
	if err != nil {
		return err
	}
	if s.now().Sub(time.UnixMilli(at)) <= reauthWindow {
		return nil
	}
	state, err := s.store.SignInState(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if state.Passkeys == 0 && !state.PasswordLogin {
		return nil
	}
	return errReauth
}

// markFresh records a successful step-up on the session of r.
func (s *Server) markFresh(r *http.Request, u User, method string) error {
	if err := s.store.MarkReauth(r.Context(), s.sessionHash(r), ms(s.now())); err != nil {
		return err
	}
	s.audit(r, u, "reauth", method)
	return nil
}

// handleReauth confirms the signed-in parent with their password. It shares the
// sign-in limits, so a stolen session cannot be used to guess the password.
func (s *Server) handleReauth(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if utf8.RuneCountInString(in.Password) > maxPasswordLen {
		return errf(http.StatusBadRequest, "The password must be at most %d characters.", maxPasswordLen)
	}
	ip, now := s.clientIP(r), s.now()
	if wait := s.guard.wait(ip, u.Email, now); wait > 0 {
		return tooManyAttempts(w, wait)
	}
	hash, err := s.store.PasswordHash(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if hash == "" {
		return errf(http.StatusConflict, "Password sign-in is off. Confirm with a passkey instead.")
	}
	if !s.guard.reserve(ip, now) {
		w.Header().Set("Retry-After", "60")
		return errf(http.StatusTooManyRequests, "Too many sign-in attempts. Try again in a moment.")
	}
	ok, err := verifyPasswordLimited(r.Context(), in.Password, hash)
	if err != nil {
		return err
	}
	if !ok {
		notify := s.guard.failed(r.Context(), ip, u.Email, now, true)
		s.record(r.Context(), NewAudit{ActorID: u.ID, ActorName: u.Email, Kind: "login_failed", Detail: "password (confirm)"}, r)
		if notify {
			s.alertRepeatedFailures(u.Email)
		}
		return errf(http.StatusForbidden, "The password is wrong.")
	}
	s.guard.succeeded(r.Context(), ip, u.Email, now)
	if err := s.markFresh(r, u, "password"); err != nil {
		return err
	}
	writeOK(w)
	return nil
}

// handleReauthPasskeyBegin starts a passkey assertion for the signed-in parent.
func (s *Server) handleReauthPasskeyBegin(w http.ResponseWriter, r *http.Request, u User) error {
	ip := s.clientIP(r)
	if err := s.throttled(w, s.passkeyThrottle, ip); err != nil {
		return err
	}
	if err := s.throttled(w, s.ceremonyThrottle, ip); err != nil {
		return err
	}
	s.ceremonyThrottle.fail(ip, s.now())
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	wu, err := s.loadWebAuthnUser(r.Context(), u)
	if err != nil {
		return err
	}
	if len(wu.creds) == 0 {
		return errf(http.StatusConflict, "You have no passkey. Confirm with your password instead.")
	}
	assertion, session, err := wa.BeginLogin(wu, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return fmt.Errorf("begin passkey confirmation: %w", err)
	}
	id := s.ceremonies.put(ceremony{kind: "reauth", userID: u.ID, data: *session}, s.now())
	writeJSON(w, http.StatusOK, map[string]any{"ceremony": id, "options": assertion})
	return nil
}

// handleReauthPasskeyFinish checks the assertion against the signed-in parent's
// own passkeys.
func (s *Server) handleReauthPasskeyFinish(w http.ResponseWriter, r *http.Request, u User) error {
	ip := s.clientIP(r)
	if err := s.throttled(w, s.passkeyThrottle, ip); err != nil {
		return err
	}
	var in ceremonyRequest
	if err := decodeJSON(w, r, &in, maxCeremonyBody); err != nil {
		return err
	}
	reject := func(status int, msg string) error {
		s.passkeyThrottle.fail(ip, s.now())
		s.record(r.Context(), NewAudit{ActorID: u.ID, ActorName: u.Email, Kind: "login_failed", Detail: "passkey (confirm)"}, r)
		return errf(status, "%s", msg)
	}
	cer, ok := s.ceremonies.take(in.Ceremony, "reauth", s.now())
	if !ok || cer.userID != u.ID {
		return reject(http.StatusBadRequest, "That confirmation expired. Try again.")
	}
	wa, err := s.relyingParty(r)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Credential)
	if err != nil {
		return reject(http.StatusBadRequest, "That passkey could not be read.")
	}
	wu, err := s.loadWebAuthnUser(r.Context(), u)
	if err != nil {
		return err
	}
	cred, err := wa.ValidateLogin(wu, cer.data, parsed)
	if err != nil {
		s.log.Info("passkey confirmation rejected", "err", err)
		return reject(http.StatusForbidden, passkeyFailMsg)
	}
	if cred.Authenticator.CloneWarning {
		s.log.Warn("passkey confirmation refused: signature counter went backwards", "user", u.ID)
		return reject(http.StatusForbidden, passkeyFailMsg)
	}
	if err := s.store.TouchPasskey(r.Context(), *cred, ms(s.now())); err != nil {
		return err
	}
	s.passkeyThrottle.reset(ip)
	if err := s.markFresh(r, u, "passkey"); err != nil {
		return err
	}
	writeOK(w)
	return nil
}
