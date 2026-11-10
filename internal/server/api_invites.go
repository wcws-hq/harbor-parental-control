package server

import (
	"errors"
	"net/http"
	"net/url"
	"time"
)

const inviteTTL = 24 * time.Hour

// InviteView is what a token holder may learn about an invitation.
type InviteView struct {
	Valid bool   `json:"valid"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Reset bool   `json:"reset"` // a sign-in reset for an existing parent
}

// newInvite stores an invitation and returns the shareable link.
func (s *Server) newInvite(r *http.Request, by User, inv Invite) (map[string]any, error) {
	token := newToken()
	now := s.now()
	inv.TokenHash, inv.CreatedBy = hashToken(token), by.ID
	inv.CreatedAt, inv.ExpiresAt = ms(now), ms(now.Add(inviteTTL))
	if err := s.store.CreateInvite(r.Context(), inv); err != nil {
		if errors.Is(err, errLimit) {
			return nil, errf(http.StatusConflict, "There are too many open invitations. Wait for one to expire first.")
		}
		return nil, err
	}
	link := s.publicBase(r) + "/join?token=" + url.QueryEscape(token)
	return map[string]any{"url": link, "expiresAt": inv.ExpiresAt}, nil
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request, u User) error {
	var in struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	name, ok := cleanText(in.Name, 60)
	if !ok || name == "" {
		return errf(http.StatusBadRequest, "Enter a name of up to 60 characters.")
	}
	var email string
	if in.Email != "" {
		var err error
		if email, err = normalizeEmail(in.Email); err != nil {
			return err
		}
	}
	out, err := s.newInvite(r, u, Invite{Name: name, Email: email})
	if err != nil {
		return err
	}
	s.audit(r, u, "invite_created", name)
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleResetLogin(w http.ResponseWriter, r *http.Request, u User) error {
	id := r.PathValue("id")
	if id == u.ID {
		return errf(http.StatusBadRequest, "Use Security to change your own sign-in.")
	}
	target, err := s.store.UserByID(r.Context(), id)
	if err != nil {
		return err
	}
	out, err := s.newInvite(r, u, Invite{UserID: target.ID, Name: target.Name, Email: target.Email})
	if err != nil {
		return err
	}
	s.audit(r, u, "login_reset", target.Name)
	writeJSON(w, http.StatusOK, out)
	return nil
}

var errInviteGone = errf(http.StatusNotFound, "This invitation link is no longer valid.")

// liveInvite resolves a token. Unknown, expired and used tokens look the same,
// and repeated misses from one address are throttled.
func (s *Server) liveInvite(w http.ResponseWriter, r *http.Request, token string) (Invite, error) {
	ip := s.clientIP(r)
	if err := s.throttled(w, s.inviteThrottle, ip); err != nil {
		return Invite{}, err
	}
	inv, err := s.store.LiveInvite(r.Context(), hashToken(token), ms(s.now()))
	if errors.Is(err, ErrNotFound) {
		s.inviteThrottle.fail(ip, s.now())
		return Invite{}, errInviteGone
	}
	return inv, err
}

func (s *Server) handleInviteInfo(w http.ResponseWriter, r *http.Request) error {
	inv, err := s.liveInvite(w, r, r.PathValue("token"))
	if err != nil {
		if errors.Is(err, errInviteGone) {
			writeJSON(w, http.StatusOK, InviteView{})
			return nil
		}
		return err
	}
	writeJSON(w, http.StatusOK, InviteView{Valid: true, Name: inv.Name, Email: inv.Email, Reset: inv.UserID != ""})
	return nil
}

// handleInviteAccept creates the parent (or resets an existing one) and signs
// them in. Without a password the account has password sign-in switched off
// and the new session is its only way in: the client registers a passkey with
// it straight away. An account left in that state is listed to the other
// parents as having no passkey, and any of them can issue a new link.
func (s *Server) handleInviteAccept(w http.ResponseWriter, r *http.Request) error {
	var in userInput
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	inv, err := s.liveInvite(w, r, r.PathValue("token"))
	if err != nil {
		return err
	}
	acc := AcceptedInvite{Name: inv.Name, Email: inv.Email}
	if inv.UserID == "" {
		name, ok := cleanText(in.Name, 60)
		if !ok || name == "" {
			return errf(http.StatusBadRequest, "Enter a name of up to 60 characters.")
		}
		email, err := normalizeEmail(in.Email)
		if err != nil {
			return err
		}
		acc.Name, acc.Email = name, email
	}
	if in.Password != "" {
		if err := checkPassword(in.Password); err != nil {
			return err
		}
		if acc.PasswordHash, err = hashPasswordLimited(r.Context(), in.Password); err != nil {
			return err
		}
	}
	u, err := s.store.AcceptInvite(r.Context(), inv.TokenHash, ms(s.now()), acc, newID())
	switch {
	case errors.Is(err, ErrNotFound):
		return errInviteGone
	case errors.Is(err, ErrConflict):
		return errf(http.StatusConflict, "A parent with that email already exists.")
	case err != nil:
		return err
	}
	if err := s.startSession(w, r, u); err != nil {
		return err
	}
	method := "new parent"
	if inv.UserID != "" {
		method = "sign-in reset"
	}
	s.audit(r, u, "invite_used", method)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "passkeys": 0, "passwordLogin": acc.PasswordHash != ""})
	return nil
}

// handleAudit lists the newest account events.
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, _ User) error {
	limit, err := queryInt(r, "limit", auditDefaultRows, 1, auditMaxRows)
	if err != nil {
		return err
	}
	rows, err := s.store.Audit(r.Context(), int(limit))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}
