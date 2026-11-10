package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"harbor/internal/proto"
)

const (
	wsPingEvery    = 25 * time.Second
	wsReadTimeout  = 60 * time.Second
	wsWriteTimeout = 10 * time.Second
	wsQueueSize    = 64
	wsReadLimit    = maxEventsBody + 64<<10
)

// agentConn is one live agent socket. Writes go through a single writer
// goroutine fed by out; any goroutine may call send.
type agentConn struct {
	deviceID string
	ws       *websocket.Conn
	out      chan []byte
	ctx      context.Context
	cancel   context.CancelFunc

	closing atomic.Bool

	mu    sync.Mutex
	state *proto.DeviceState // last state in the form it was broadcast, to skip no-op updates
}

func newAgentConn(parent context.Context, deviceID string, ws *websocket.Conn) *agentConn {
	ctx, cancel := context.WithCancel(parent)
	return &agentConn{deviceID: deviceID, ws: ws, out: make(chan []byte, wsQueueSize), ctx: ctx, cancel: cancel}
}

// send queues one envelope. It reports false when the agent is gone or too
// slow; a connection whose queue is full is dropped so it can reconnect clean.
func (c *agentConn) send(t string, v any) bool {
	b, err := proto.Pack(t, v)
	if err != nil {
		return false
	}
	if c.closing.Load() {
		return false
	}
	select {
	case <-c.ctx.Done():
		return false
	default:
	}
	select {
	case c.out <- b:
		return true
	default:
		c.cancel()
		return false
	}
}

// writeLoop owns all writes to the socket.
func (c *agentConn) writeLoop() {
	ping := time.NewTicker(wsPingEvery)
	defer ping.Stop()
	for {
		var b []byte
		select {
		case <-c.ctx.Done():
			return
		case <-ping.C:
			var err error
			if b, err = proto.Pack(proto.MsgPing, nil); err != nil {
				return
			}
		case b = <-c.out:
		}
		wctx, cancel := context.WithTimeout(c.ctx, wsWriteTimeout)
		err := c.ws.Write(wctx, websocket.MessageText, b)
		cancel()
		if err != nil {
			c.cancel()
			return
		}
	}
}

// close ends the connection with a reason the agent can log. It never blocks:
// the close frame is sent first and the connection context is only cancelled
// once the peer answered (or the library gave up after its own timeout), so
// the agent sees the reason instead of an abrupt disconnect.
func (c *agentConn) close(status websocket.StatusCode, reason string) {
	if !c.closing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		_ = c.ws.Close(status, reason)
		c.cancel()
	}()
}

// hub tracks the connected agents, one socket per device.
type hub struct {
	mu    sync.Mutex
	conns map[string]*agentConn
}

func newHub() *hub { return &hub{conns: map[string]*agentConn{}} }

// add registers c and returns the connection it replaced, if any.
func (h *hub) add(c *agentConn) *agentConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	old := h.conns[c.deviceID]
	h.conns[c.deviceID] = c
	return old
}

// remove unregisters c if it is still the registered socket of its device.
func (h *hub) remove(c *agentConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.deviceID] != c {
		return false
	}
	delete(h.conns, c.deviceID)
	return true
}

func (h *hub) get(deviceID string) *agentConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[deviceID]
}

func (h *hub) online(deviceID string) bool { return h.get(deviceID) != nil }

func (h *hub) ids() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.conns))
	for id := range h.conns {
		out = append(out, id)
	}
	return out
}

// send queues a message to one device and reports whether it was queued.
func (h *hub) send(deviceID, t string, v any) bool {
	c := h.get(deviceID)
	return c != nil && c.send(t, v)
}

// closeAll ends every socket (server shutdown).
func (h *hub) closeAll() {
	h.mu.Lock()
	conns := make([]*agentConn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		c.close(websocket.StatusGoingAway, "server shutting down")
	}
}
