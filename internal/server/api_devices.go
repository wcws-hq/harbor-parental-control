package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"harbor/internal/proto"
)

// DeviceLive is the REST shape of a device.
type DeviceLive struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	OS           string             `json:"os"`
	Hostname     string             `json:"hostname"`
	AgentVersion string             `json:"agentVersion"`
	Online       bool               `json:"online"`
	LastSeen     int64              `json:"lastSeen"`
	PairedAt     int64              `json:"pairedAt"`
	State        *proto.DeviceState `json:"state"`
	Accounts     []Account          `json:"accounts"`
}

// live converts a stored device to its REST shape. Session profile ids are
// filled from the current account mapping.
func (s *Server) live(d *Device) DeviceLive {
	state := d.State
	if state != nil {
		cp := *state
		cp.Sessions = append([]proto.Session(nil), state.Sessions...)
		for i := range cp.Sessions {
			for _, a := range d.Accounts {
				if a.User == cp.Sessions[i].User && a.ProfileID != nil {
					cp.Sessions[i].ProfileID = *a.ProfileID
				}
			}
		}
		state = &cp
	}
	return DeviceLive{
		ID: d.ID, Name: d.Name, OS: d.OS, Hostname: d.Hostname, AgentVersion: d.AgentVersion,
		Online: s.hub.online(d.ID), LastSeen: d.LastSeen, PairedAt: d.PairedAt, State: state, Accounts: d.Accounts,
	}
}

// publishDevice tells the phones that a device changed.
func (s *Server) publishDevice(ctx context.Context, id string) {
	d, err := s.store.Device(ctx, id)
	if err != nil {
		return
	}
	s.sse.publish("device", s.live(d))
}

func (s *Server) respondDevice(w http.ResponseWriter, r *http.Request, id string) error {
	d, err := s.store.Device(r.Context(), id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.live(d))
	return nil
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request, _ User) error {
	ds, err := s.store.Devices(r.Context())
	if err != nil {
		return err
	}
	out := make([]DeviceLive, len(ds))
	for i, d := range ds {
		out[i] = s.live(d)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleRenameDevice(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	name, ok := cleanText(in.Name, 60)
	if !ok || name == "" {
		return errf(http.StatusBadRequest, "Enter a name of up to 60 characters.")
	}
	if err := s.store.RenameDevice(r.Context(), id, name); err != nil {
		return err
	}
	s.publishDevice(r.Context(), id)
	return s.respondDevice(w, r, id)
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	if err := s.store.DeleteDevice(r.Context(), id); err != nil {
		return err
	}
	// The token is gone from the database, so the agent cannot reconnect. The
	// close reason tells a connected agent why it is being dropped.
	if c := s.hub.get(id); c != nil {
		c.close(websocket.StatusPolicyViolation, "revoked")
	}
	s.screens.clear(id)
	writeOK(w)
	return nil
}

func (s *Server) handleSetAccount(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	user := strings.ToLower(strings.TrimSpace(r.PathValue("user")))
	if user == "" || len(user) > 128 {
		return errf(http.StatusBadRequest, "Enter a valid account name.")
	}
	var in struct {
		ProfileID *string `json:"profileId"`
		Parent    bool    `json:"parent"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if in.ProfileID != nil && *in.ProfileID == "" {
		in.ProfileID = nil
	}
	if in.ProfileID != nil && in.Parent {
		return errf(http.StatusBadRequest, "An account cannot be both a child and a parent.")
	}
	if _, err := s.store.Device(r.Context(), id); err != nil {
		return err
	}
	if in.ProfileID != nil {
		if _, err := s.store.Profile(r.Context(), *in.ProfileID, s.now()); err != nil {
			return errf(http.StatusBadRequest, "That child does not exist.")
		}
	}
	if err := s.store.SetAccount(r.Context(), id, user, in.ProfileID, in.Parent, ms(s.now())); err != nil {
		return err
	}
	if err := s.policyChanged(r.Context(), policyScope{Devices: []string{id}}); err != nil {
		return err
	}
	s.publishDevice(r.Context(), id)
	return s.respondDevice(w, r, id)
}

// ---------------------------------------------------------------- pairing

func (s *Server) handlePairing(w http.ResponseWriter, r *http.Request, u User) error {
	code, err := newPairCode()
	if err != nil {
		return err
	}
	now := s.now()
	exp := now.Add(pairCodeTTL)
	if err := s.store.CreatePairingCode(r.Context(), hashToken(code), u.ID, ms(now), ms(exp)); err != nil {
		return err
	}
	dashed := code[:4] + "-" + code[4:]
	writeJSON(w, http.StatusOK, map[string]any{
		"code":      dashed,
		"expiresAt": ms(exp),
		"serverUrl": s.baseURL(r),
		"downloads": s.downloadLinks(),
		"install":   installURLs(dashed),
	})
	return nil
}

// baseURL is the public address of this server as seen by the caller.
func (s *Server) baseURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	host := r.Host
	if s.cfg.TrustProxy {
		if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
			host = strings.TrimSpace(strings.Split(fh, ",")[0])
		}
	}
	return scheme + "://" + host
}

// downloadFiles are the installer archives the build script produces: the key
// the phone app expects, the install script's operating system and the
// processor type the archive is for.
var downloadFiles = []struct{ key, os, arch, file string }{
	{"windows", "windows", "amd64", "harbor-windows-amd64.zip"},
	{"windowsArm64", "windows", "arm64", "harbor-windows-arm64.zip"},
	{"darwinArm64", "mac", "arm64", "harbor-darwin-arm64.tar.gz"},
	{"darwinAmd64", "mac", "amd64", "harbor-darwin-amd64.tar.gz"},
}

// downloadLink is the URL path of an installer archive, or false when the file
// is not in the downloads directory. The link carries the file's modification
// time so a CDN never serves a stale copy (or a cached 404) after the
// installers are replaced.
func (s *Server) downloadLink(file string) (string, bool) {
	if s.cfg.DownloadsDir == "" {
		return "", false
	}
	st, err := os.Stat(filepath.Join(s.cfg.DownloadsDir, file))
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return "/downloads/" + file + "?v=" + strconv.FormatInt(st.ModTime().Unix(), 10), true
}

// downloadLinks lists the installers that exist in the downloads directory.
func (s *Server) downloadLinks() map[string]string {
	out := map[string]string{}
	for _, f := range downloadFiles {
		if link, ok := s.downloadLink(f.file); ok {
			out[f.key] = link
		}
	}
	return out
}

// ---------------------------------------------------------------- live screen

type screenStore struct {
	mu sync.Mutex
	m  map[string]proto.Screen
}

func newScreenStore() *screenStore { return &screenStore{m: map[string]proto.Screen{}} }

func (st *screenStore) put(id string, sc proto.Screen) {
	st.mu.Lock()
	st.m[id] = sc
	st.mu.Unlock()
}

func (st *screenStore) get(id string) (proto.Screen, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	sc, ok := st.m[id]
	return sc, ok
}

func (st *screenStore) clear(id string) {
	st.mu.Lock()
	delete(st.m, id)
	st.mu.Unlock()
}

const screenTTLSec = 30

func (s *Server) handleScreen(w http.ResponseWriter, r *http.Request, _ User) error {
	id := r.PathValue("id")
	var in struct {
		On bool `json:"on"`
	}
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if _, err := s.store.Device(r.Context(), id); err != nil {
		return err
	}
	cmd := proto.Cmd{Cmd: proto.CmdScreenOff}
	if in.On {
		cmd = proto.Cmd{Cmd: proto.CmdScreenOn, TTLSec: screenTTLSec}
	} else {
		s.screens.clear(id)
	}
	online := s.hub.send(id, proto.MsgCmd, cmd)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "online": online})
	return nil
}

func (s *Server) handleScreenJPG(w http.ResponseWriter, r *http.Request, _ User) error {
	sc, ok := s.screens.get(r.PathValue("id"))
	if !ok {
		return errf(http.StatusNotFound, "No screen image yet.")
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Ts", strconv.FormatInt(sc.TS, 10))
	h.Set("Content-Length", strconv.Itoa(len(sc.JPEG)))
	_, _ = w.Write(sc.JPEG)
	return nil
}
