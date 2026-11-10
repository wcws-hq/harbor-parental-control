package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/proto"
)

const (
	pairCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no I, L, O, 0, 1
	pairCodeLen      = 8
	pairCodeTTL      = 15 * time.Minute

	maxEventData = 64 << 10
	// maxBatchEvents is the most events an agent sends in one batch (the
	// agent's spool.MaxBatch). A bigger batch is refused and the socket closed.
	maxBatchEvents = 200
	maxScreenJPG   = 4 << 20
)

// newPairCode returns a random code of pairCodeLen characters drawn uniformly
// from the alphabet.
func newPairCode() (string, error) {
	out := make([]byte, pairCodeLen)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(pairCodeAlphabet))))
		if err != nil {
			return "", err
		}
		out[i] = pairCodeAlphabet[n.Int64()]
	}
	return string(out), nil
}

// normalizePairCode uppercases and strips separators; ok is false unless the
// result has the right length and only uses the code alphabet.
func normalizePairCode(s string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r == '-' || r == ' ' {
			continue
		}
		if !strings.ContainsRune(pairCodeAlphabet, r) {
			return "", false
		}
		b.WriteRune(r)
	}
	code := b.String()
	return code, len(code) == pairCodeLen
}

func (s *Server) handleAgentPair(w http.ResponseWriter, r *http.Request) error {
	ip := s.clientIP(r)
	now := s.now()
	if wait, blocked := s.pairThrottle.blocked(ip, now); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		return errf(http.StatusTooManyRequests, "Too many pairing attempts. Try again later.")
	}
	s.pairThrottle.fail(ip, now) // every attempt counts, a valid code is not guessable

	var req proto.PairRequest
	if err := decodeJSON(w, r, &req, maxBody); err != nil {
		return err
	}
	code, ok := normalizePairCode(req.Code)
	if !ok {
		return errf(http.StatusBadRequest, "That pairing code is not valid or has expired.")
	}
	if req.OS != "windows" && req.OS != "darwin" {
		return errf(http.StatusBadRequest, "Unsupported operating system.")
	}
	hostname, ok := cleanText(req.Hostname, 255)
	if !ok {
		return errf(http.StatusBadRequest, "The computer name is not valid.")
	}
	version, _ := cleanText(truncate(req.Version, 64), 64)
	arch, _ := cleanText(truncate(req.Arch, 32), 32)
	name := hostname
	if name == "" {
		name = "Computer"
	}
	token := newToken()
	d := &Device{ID: newID(), Name: truncate(name, 60), OS: req.OS, Arch: arch, Hostname: hostname, AgentVersion: version}
	if err := s.store.PairDevice(r.Context(), hashToken(code), d, hashToken(token), ms(now)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return errf(http.StatusBadRequest, "That pairing code is not valid or has expired.")
		}
		return err
	}
	s.log.Info("device paired", "device", d.ID, "os", d.OS, "hostname", d.Hostname)
	s.publishDevice(r.Context(), d.ID)
	writeJSON(w, http.StatusOK, proto.PairResponse{DeviceID: d.ID, Token: token})
	return nil
}

// ---------------------------------------------------------------- websocket

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	dev, err := s.authAgent(r)
	if err != nil {
		s.respondErr(w, r, err)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has already answered the client
	}
	ws.SetReadLimit(wsReadLimit)

	c := newAgentConn(s.ctx, dev.ID, ws)
	if old := s.hub.add(c); old != nil {
		old.close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	s.spawn(c.writeLoop)
	defer func() {
		c.cancel()
		_ = ws.CloseNow()
		if s.hub.remove(c) {
			s.agentOffline(dev.ID)
		}
	}()

	ctx := c.ctx
	rev, err := s.store.Rev(ctx)
	if err != nil {
		s.log.Error("agent connect: read revision", "device", dev.ID, "err", err)
		return
	}
	c.send(proto.MsgWelcome, proto.Welcome{ServerTime: ms(s.now()), PolicyRev: rev})
	s.publishDevice(ctx, dev.ID)

	for {
		rctx, cancel := context.WithTimeout(ctx, wsReadTimeout)
		typ, data, err := ws.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var env proto.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			ws.Close(websocket.StatusInvalidFramePayloadData, "invalid frame")
			return
		}
		s.handleAgentMessage(ctx, c, dev, env)
	}
}

func (s *Server) agentOffline(deviceID string) {
	ctx := context.WithoutCancel(s.ctx)
	if err := s.store.TouchDevice(ctx, deviceID, ms(s.now())); err != nil {
		s.log.Warn("record last seen", "device", deviceID, "err", err)
	}
	s.screens.clear(deviceID)
	s.publishDevice(ctx, deviceID)
}

func (s *Server) handleAgentMessage(ctx context.Context, c *agentConn, dev *Device, env proto.Envelope) {
	var err error
	switch env.T {
	case proto.MsgHello:
		var h proto.Hello
		if err = json.Unmarshal(env.Data, &h); err == nil {
			err = s.onHello(ctx, c, dev, h)
		}
	case proto.MsgState:
		var st proto.DeviceState
		if err = json.Unmarshal(env.Data, &st); err == nil {
			err = s.onState(ctx, c, dev, &st)
		}
	case proto.MsgEvents:
		var b proto.EventsBatch
		if err = json.Unmarshal(env.Data, &b); err == nil {
			if len(b.Events) > maxBatchEvents {
				c.close(websocket.StatusMessageTooBig, "too many events in one batch")
				return
			}
			if err = s.ingest(ctx, dev, b); err == nil {
				c.send(proto.MsgAck, proto.Ack{Seq: b.Seq})
			}
		}
	case proto.MsgAsk:
		var a proto.Ask
		if err = json.Unmarshal(env.Data, &a); err == nil {
			err = s.onAsk(ctx, dev, a)
		}
	case proto.MsgScreen:
		var sc proto.Screen
		if err = json.Unmarshal(env.Data, &sc); err == nil {
			s.onScreen(dev.ID, sc)
		}
	case proto.MsgPong:
	}
	if err != nil {
		s.log.Warn("agent message failed", "device", dev.ID, "type", env.T, "err", err)
	}
}

func (s *Server) onHello(ctx context.Context, c *agentConn, dev *Device, h proto.Hello) error {
	if h.OS != "windows" && h.OS != "darwin" {
		h.OS = dev.OS
	}
	h.Version = truncate(h.Version, 64)
	h.Arch = truncate(h.Arch, 32)
	h.Hostname = truncate(h.Hostname, 255)
	if err := s.store.UpdateHello(ctx, dev.ID, h, ms(s.now())); err != nil {
		return err
	}
	rev, err := s.store.Rev(ctx)
	if err != nil {
		return err
	}
	if h.PolicyRev != rev {
		c.send(proto.MsgPolicy, proto.PolicyNotice{Rev: rev})
	}
	s.publishDevice(ctx, dev.ID)
	return nil
}

// sanitizeState bounds an agent-supplied state and stamps it with server time.
// It returns the OS accounts the state mentions; the administrator flag is
// known only for those listed as sessions.
func (s *Server) sanitizeState(st *proto.DeviceState) []accountSeen {
	st.TS = ms(s.now())
	st.ActiveUser = strings.ToLower(truncate(strings.TrimSpace(st.ActiveUser), 128))
	if len(st.Sessions) > 32 {
		st.Sessions = st.Sessions[:32]
	}
	var seen []accountSeen
	index := map[string]int{}
	add := func(user string, admin *bool) {
		if user == "" {
			return
		}
		if i, ok := index[user]; ok {
			if admin != nil {
				seen[i].Admin = admin
			}
			return
		}
		index[user] = len(seen)
		seen = append(seen, accountSeen{User: user, Admin: admin})
	}
	add(st.ActiveUser, nil)
	for i := range st.Sessions {
		st.Sessions[i].User = strings.ToLower(truncate(strings.TrimSpace(st.Sessions[i].User), 128))
		st.Sessions[i].ProfileID = ""
		admin := st.Sessions[i].Admin
		add(st.Sessions[i].User, &admin)
	}
	if st.Sessions == nil {
		st.Sessions = []proto.Session{}
	}
	used := make(map[string]int, len(st.UsedTodaySec))
	for u, sec := range st.UsedTodaySec {
		if len(used) >= 64 {
			break
		}
		u = strings.ToLower(truncate(strings.TrimSpace(u), 128))
		if u != "" && sec >= 0 {
			used[u] = sec
			add(u, nil)
		}
	}
	st.UsedTodaySec = used
	if st.Foreground != nil {
		st.Foreground.App = truncate(st.Foreground.App, 200)
		st.Foreground.Title = truncate(st.Foreground.Title, 300)
	}
	if st.Site != nil {
		st.Site.Host = truncate(st.Site.Host, 253)
		st.Site.URL = truncate(st.Site.URL, 2048)
		st.Site.Title = truncate(st.Site.Title, 300)
	}
	if len(st.Health.Issues) > 20 {
		st.Health.Issues = st.Health.Issues[:20]
	}
	for i := range st.Health.Issues {
		st.Health.Issues[i] = truncate(st.Health.Issues[i], 200)
	}
	if st.Health.Issues == nil {
		st.Health.Issues = []string{}
	}
	return seen
}

func (s *Server) onState(ctx context.Context, c *agentConn, dev *Device, st *proto.DeviceState) error {
	seen := s.sanitizeState(st)
	accountsChanged, err := s.syncAccounts(ctx, dev.ID, seen)
	if err != nil {
		return err
	}
	if err := s.store.SaveState(ctx, dev.ID, st, st.TS); err != nil {
		return err
	}
	cmp := *st
	cmp.TS = 0
	c.mu.Lock()
	changed := c.state == nil || !reflect.DeepEqual(*c.state, cmp)
	c.state = &cmp
	c.mu.Unlock()
	if changed || accountsChanged {
		s.publishDevice(ctx, dev.ID)
	}
	return nil
}

var agentKinds = map[string]bool{
	proto.KindSession: true, proto.KindWeb: true, proto.KindSearch: true, proto.KindBlock: true,
	proto.KindApp: true, proto.KindUsage: true, proto.KindAlert: true, proto.KindTamper: true,
}

// ingest stores a batch of at most maxBatchEvents events in one transaction
// and idempotently. Invalid events are dropped (and still acknowledged,
// otherwise the agent would resend them forever).
func (s *Server) ingest(ctx context.Context, dev *Device, b proto.EventsBatch) error {
	now := s.now()
	seen := make([]accountSeen, 0, 4)
	for i := range b.Events {
		u := strings.ToLower(truncate(strings.TrimSpace(b.Events[i].User), 128))
		b.Events[i].User = u
		if u != "" {
			seen = append(seen, accountSeen{User: u})
		}
	}
	accountsChanged, err := s.syncAccounts(ctx, dev.ID, seen)
	if err != nil {
		return err
	}
	accounts, err := s.store.AccountProfiles(ctx, dev.ID)
	if err != nil {
		return err
	}
	name := dev.Name
	if fresh, err := s.store.Device(ctx, dev.ID); err == nil {
		name = fresh.Name
	}
	var rows []eventRow
	for _, e := range b.Events {
		if e.ID == "" || len(e.ID) > 128 || !agentKinds[e.Kind] {
			continue
		}
		data := bytes.TrimSpace(e.Data)
		if len(data) == 0 {
			data = []byte("{}")
		}
		if len(data) > maxEventData || !json.Valid(data) {
			continue
		}
		ts := e.TS
		if ts <= 0 || ts > ms(now.Add(24*time.Hour)) {
			ts = ms(now)
		}
		profileID := accounts[e.User]
		data = s.annotateKeyword(ctx, e.Kind, profileID, data)
		rows = append(rows, eventRow{DeviceID: dev.ID, EventID: e.ID, ProfileID: profileID, User: e.User, TS: ts, Kind: e.Kind, Data: data})
	}
	seqs, err := s.store.InsertEvents(ctx, rows)
	if err != nil {
		return err
	}
	var stored []proto.StoredEvent
	for i, row := range rows {
		if seqs[i] == 0 {
			continue
		}
		stored = append(stored, proto.StoredEvent{
			Seq: seqs[i], DeviceID: dev.ID, DeviceName: name, ProfileID: row.ProfileID,
			User: row.User, TS: row.TS, Kind: row.Kind, Data: row.Data,
		})
	}
	if accountsChanged {
		s.publishDevice(ctx, dev.ID)
	}
	for _, ev := range stored {
		s.publishActivity(ev)
		s.triggerEventNotice(ev)
	}
	return nil
}

func (s *Server) publishActivity(ev proto.StoredEvent) {
	if ev.Kind != proto.KindUsage {
		s.sse.publish("activity", ev)
	}
}

// ---------------------------------------------------------------- screen frames

func (s *Server) onScreen(deviceID string, sc proto.Screen) {
	if len(sc.JPEG) < 4 || len(sc.JPEG) > maxScreenJPG || sc.JPEG[0] != 0xFF || sc.JPEG[1] != 0xD8 {
		return
	}
	sc.TS = ms(s.now())
	s.screens.put(deviceID, sc)
}
