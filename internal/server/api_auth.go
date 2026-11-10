package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	netmail "net/mail"
	"strings"
	"sync"
	"unicode/utf8"
)

// argonSlots bounds concurrent password hashing; each run uses 64 MiB.
var argonSlots = make(chan struct{}, 4)

func hashPasswordLimited(ctx context.Context, pw string) (string, error) {
	select {
	case argonSlots <- struct{}{}:
		defer func() { <-argonSlots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return hashPassword(pw)
}

func verifyPasswordLimited(ctx context.Context, pw, encoded string) (bool, error) {
	select {
	case argonSlots <- struct{}{}:
		defer func() { <-argonSlots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return verifyPassword(pw, encoded), nil
}

// dummyHash is verified against when the email is unknown so that the response
// time does not reveal which accounts exist.
var dummyHash = sync.OnceValue(func() string {
	h, err := hashPassword("harbor-dummy-password")
	if err != nil {
		panic(err)
	}
	return h
})

type userInput struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (in *userInput) validate() error {
	name, ok := cleanText(in.Name, 60)
	if !ok || name == "" {
		return errf(http.StatusBadRequest, "Enter a name of up to 60 characters.")
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return err
	}
	if err := checkPassword(in.Password); err != nil {
		return err
	}
	in.Name, in.Email = name, email
	return nil
}

func normalizeEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	a, err := netmail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" || len(s) > 254 {
		return "", errf(http.StatusBadRequest, "Enter a valid email address.")
	}
	return s, nil
}

func checkPassword(p string) error {
	n := utf8.RuneCountInString(p)
	if n < minPasswordLen {
		return errf(http.StatusBadRequest, "The password must be at least %d characters.", minPasswordLen)
	}
	if n > maxPasswordLen {
		return errf(http.StatusBadRequest, "The password must be at most %d characters.", maxPasswordLen)
	}
	return nil
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) error {
	n, err := s.store.UserCount(r.Context())
	if err != nil {
		return err
	}
	resp := map[string]any{"user": nil, "needsSetup": n == 0}
	if n == 0 && s.cfg.SetupToken != "" {
		resp["setupTokenRequired"] = true
	}
	if u, _, err := s.sessionUser(w, r); err == nil {
		state, err := s.store.SignInState(r.Context(), u.ID)
		if err != nil {
			return err
		}
		resp["user"] = u
		resp["passkeys"] = state.Passkeys
		resp["passwordLogin"] = state.PasswordLogin
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// tokenMatches compares a presented secret to the configured one in constant time.
func tokenMatches(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		userInput
		SetupToken string `json:"setupToken"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if want := s.cfg.SetupToken; want != "" {
		ip := s.clientIP(r)
		if err := s.throttled(w, s.setupThrottle, ip); err != nil {
			return err
		}
		if !tokenMatches(in.SetupToken, want) {
			s.setupThrottle.fail(ip, s.now())
			return errf(http.StatusForbidden, "The setup token is wrong. It is the HARBOR_SETUP_TOKEN setting of the server.")
		}
	}
	if err := in.validate(); err != nil {
		return err
	}
	hash, err := hashPasswordLimited(r.Context(), in.Password)
	if err != nil {
		return err
	}
	u := User{ID: newID(), Name: in.Name, Email: in.Email, CreatedAt: ms(s.now())}
	if err := s.store.CreateFirstUser(r.Context(), u, hash); err != nil {
		if errors.Is(err, ErrConflict) {
			return errf(http.StatusConflict, "Harbor is already set up. Sign in instead.")
		}
		return err
	}
	if err := s.startSession(w, r, u); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
	return nil
}

// loginFailMsg is the one answer to a wrong password, an unknown email and an
// account that has no password sign-in.
const loginFailMsg = "The email or password is wrong, or this account signs in with a passkey."

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return err
	}
	ip := s.clientIP(r)
	now := s.now()
	if wait := s.guard.wait(ip, email, now); wait > 0 {
		return tooManyAttempts(w, wait)
	}
	if utf8.RuneCountInString(in.Password) > maxPasswordLen {
		return errf(http.StatusBadRequest, "The password must be at most %d characters.", maxPasswordLen)
	}
	u, hash, passwordLogin, err := s.store.UserByEmail(r.Context(), email)
	known := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	// Unknown accounts and accounts with password sign-in off verify against
	// a dummy hash, so the answer and its timing look the same.
	usable := known && passwordLogin
	if !usable {
		hash = dummyHash()
	}
	// Only an attempt that gets this far hashes a password, so only it is counted.
	if !s.guard.reserve(ip, now) {
		w.Header().Set("Retry-After", "60")
		return errf(http.StatusTooManyRequests, "Too many sign-in attempts. Try again in a moment.")
	}
	ok, err := verifyPasswordLimited(r.Context(), in.Password, hash)
	if err != nil {
		return err
	}
	if !ok || !usable {
		notify := s.guard.failed(r.Context(), ip, email, now, known)
		if known {
			s.record(r.Context(), NewAudit{ActorID: u.ID, ActorName: email, Kind: "login_failed", Detail: "password"}, r)
		} else {
			// Guesses at unknown emails can come in any number: one row per
			// address and ten minutes, with a counter.
			s.recordFolded(r.Context(), NewAudit{ActorName: email, Kind: "login_failed", Detail: "password"}, r)
		}
		if notify {
			s.alertRepeatedFailures(email)
		}
		return errf(http.StatusUnauthorized, "%s", loginFailMsg)
	}
	s.guard.succeeded(r.Context(), ip, email, now)
	if err := s.startSession(w, r, u); err != nil {
		return err
	}
	s.audit(r, u, "login", "password")
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) error {
	if hash := s.sessionHash(r); hash != "" {
		if err := s.store.DeleteSession(r.Context(), hash); err != nil {
			return err
		}
	}
	s.clearSessionCookie(w, r)
	writeOK(w)
	return nil
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request, _ User) error {
	users, err := s.store.ParentViews(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, users)
	return nil
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, _ User) error {
	var in userInput
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if err := in.validate(); err != nil {
		return err
	}
	hash, err := hashPasswordLimited(r.Context(), in.Password)
	if err != nil {
		return err
	}
	u := User{ID: newID(), Name: in.Name, Email: in.Email, CreatedAt: ms(s.now())}
	if err := s.store.CreateUser(r.Context(), u, hash); err != nil {
		if errors.Is(err, ErrConflict) {
			return errf(http.StatusConflict, "A parent with that email already exists.")
		}
		return err
	}
	writeJSON(w, http.StatusOK, u)
	return nil
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, self User) error {
	id := r.PathValue("id")
	if id == self.ID {
		return errf(http.StatusBadRequest, "You cannot delete your own account.")
	}
	target, err := s.store.UserByID(r.Context(), id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		if errors.Is(err, ErrConflict) {
			return errf(http.StatusConflict, "Harbor needs at least one other parent who can sign in.")
		}
		return err
	}
	s.audit(r, self, "parent_removed", target.Name)
	writeOK(w)
	return nil
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if err := checkPassword(in.Next); err != nil {
		return err
	}
	stored, err := s.store.PasswordHash(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if stored == "" {
		return errf(http.StatusConflict, "Password sign-in is off. Turn it on in Security to set a password.")
	}
	ok, err := verifyPasswordLimited(r.Context(), in.Current, stored)
	if err != nil {
		return err
	}
	if !ok {
		return errf(http.StatusForbidden, "The current password is wrong.")
	}
	hash, err := hashPasswordLimited(r.Context(), in.Next)
	if err != nil {
		return err
	}
	if err := s.store.SetPassword(r.Context(), u.ID, hash); err != nil {
		return err
	}
	// A new password ends every session, then this browser gets a fresh one.
	if err := s.store.DeleteSessions(r.Context(), u.ID); err != nil {
		return err
	}
	if err := s.startSession(w, r, u); err != nil {
		return err
	}
	writeOK(w)
	return nil
}
