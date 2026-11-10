package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

type sseMessage struct {
	event string
	data  []byte
}

type sseClient struct {
	ch chan sseMessage
}

// broker fans server events out to connected phone apps.
type broker struct {
	mu      sync.Mutex
	clients map[*sseClient]struct{}
}

func newBroker() *broker { return &broker{clients: map[*sseClient]struct{}{}} }

func (b *broker) subscribe() *sseClient {
	c := &sseClient{ch: make(chan sseMessage, 64)}
	b.mu.Lock()
	b.clients[c] = struct{}{}
	b.mu.Unlock()
	return c
}

func (b *broker) unsubscribe(c *sseClient) {
	b.mu.Lock()
	delete(b.clients, c)
	b.mu.Unlock()
}

// publish sends an event to every client. A client that cannot keep up is
// dropped; its stream ends and the browser reconnects and refetches.
func (b *broker) publish(event string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	msg := sseMessage{event: event, data: data}
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.clients {
		select {
		case c.ch <- msg:
		default:
			delete(b.clients, c)
			close(c.ch)
		}
	}
}

// handleStream implements GET /api/stream.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request, _ User) error {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.SetWriteDeadline(time.Time{})

	c := s.sse.subscribe()
	defer s.sse.unsubscribe(c)

	write := func(event string, data []byte) bool {
		var err error
		if event == "" {
			_, err = w.Write(data)
		} else {
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		}
		if err != nil {
			return false
		}
		return rc.Flush() == nil
	}

	hello, _ := json.Marshal(map[string]int64{"ts": ms(s.now())})
	if !write("", []byte("retry: 3000\n\n")) || !write("hello", hello) {
		return nil
	}
	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-s.ctx.Done():
			return nil
		case <-keepAlive.C:
			if !write("", []byte(": keep-alive\n\n")) {
				return nil
			}
		case m, ok := <-c.ch:
			if !ok || !write(m.event, m.data) {
				return nil
			}
		}
	}
}
