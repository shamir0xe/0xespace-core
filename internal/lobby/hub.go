package lobby

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Event is one server-sent event.
type Event struct {
	Name string
	Data any
}

// subBuffer events can wait for a slow client; past that it is disconnected
// (and reconnects), so one stuck connection never blocks a publisher.
const subBuffer = 64

type subscriber struct {
	ch chan Event
}

// Hub fans events out to the open SSE connections: those watching a lobby
// and those of a user (notifications for every lobby they are in). It is in
// memory, which is fine while the API runs as a single instance.
type Hub struct {
	mu     sync.Mutex
	lobby  map[string]map[*subscriber]struct{}
	user   map[string]map[*subscriber]struct{}
	closed bool
}

func NewHub() *Hub {
	return &Hub{
		lobby: make(map[string]map[*subscriber]struct{}),
		user:  make(map[string]map[*subscriber]struct{}),
	}
}

// SubscribeLobby returns the events of one lobby and a function to stop.
func (h *Hub) SubscribeLobby(lobbyID string) (<-chan Event, func()) {
	return h.subscribe(h.lobby, lobbyID)
}

// SubscribeUser returns the notifications of one user and a function to stop.
func (h *Hub) SubscribeUser(userID string) (<-chan Event, func()) {
	return h.subscribe(h.user, userID)
}

func (h *Hub) subscribe(m map[string]map[*subscriber]struct{}, key string) (<-chan Event, func()) {
	s := &subscriber{ch: make(chan Event, subBuffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(s.ch)
		return s.ch, func() {}
	}
	if m[key] == nil {
		m[key] = make(map[*subscriber]struct{})
	}
	m[key][s] = struct{}{}
	return s.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := m[key][s]; ok {
			delete(m[key], s)
			if len(m[key]) == 0 {
				delete(m, key)
			}
			close(s.ch)
		}
	}
}

func (h *Hub) PublishLobby(lobbyID string, ev Event) {
	h.publish(h.lobby, []string{lobbyID}, ev)
}

func (h *Hub) PublishUsers(userIDs []string, ev Event) {
	h.publish(h.user, userIDs, ev)
}

func (h *Hub) publish(m map[string]map[*subscriber]struct{}, keys []string, ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, key := range keys {
		for s := range m[key] {
			select {
			case s.ch <- ev:
			default: // too slow: drop the connection, the client reconnects
				delete(m[key], s)
				close(s.ch)
			}
		}
		if len(m[key]) == 0 {
			delete(m, key)
		}
	}
}

// Close ends every open stream, e.g. on shutdown; later subscriptions end at once.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for _, m := range []map[string]map[*subscriber]struct{}{h.lobby, h.user} {
		for key, subs := range m {
			for s := range subs {
				close(s.ch)
			}
			delete(m, key)
		}
	}
}

// heartbeat keeps idle connections (and proxies in between) from timing out.
const heartbeat = 25 * time.Second

// stream writes events to the client until it disconnects or events ends.
func stream(c *gin.Context, events <-chan Event) {
	w := c.Writer
	// The server's write timeout would cut a long-lived stream.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // nginx: pass events through at once
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "retry: 3000\nevent: ready\ndata: {}\n\n")
	w.Flush()

	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			w.Flush()
		case ev, ok := <-events:
			if !ok {
				return
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				_ = c.Error(err)
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, data); err != nil {
				return
			}
			w.Flush()
		}
	}
}
