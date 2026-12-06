package server

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/sshcomet/handtune/internal/ws"
)

// client is one connected WebSocket peer (a UI, or a gesture source).
type client struct {
	id   int
	conn *ws.Conn
	send chan []byte
	done chan struct{}
	once sync.Once
}

func (c *client) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.CloseGracefully()
	})
}

// trySend queues a message without blocking. It reports whether it was queued.
func (c *client) trySend(b []byte) bool {
	select {
	case c.send <- b:
		return true
	default:
		return false
	}
}

func (c *client) sendJSON(v any) {
	if b, err := json.Marshal(v); err == nil {
		c.trySend(b)
	}
}

func (c *client) writeLoop() {
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case b := <-c.send:
			if err := c.conn.WriteMessage(ws.OpText, b); err != nil {
				c.close()
				return
			}
		case <-ping.C:
			if err := c.conn.WriteMessage(ws.OpPing, nil); err != nil {
				c.close()
				return
			}
		case <-c.done:
			return
		}
	}
}

// Hub fans messages out to all connected clients.
type Hub struct {
	mu      sync.RWMutex
	clients map[*client]struct{}
	nextID  int
}

func newHub() *Hub { return &Hub{clients: map[*client]struct{}{}} }

func (h *Hub) add(conn *ws.Conn) *client {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	c := &client{id: h.nextID, conn: conn, send: make(chan []byte, 128), done: make(chan struct{})}
	h.clients[c] = struct{}{}
	return c
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.close()
}

// Count returns the number of connected clients.
func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// broadcast sends msg to every client except `except`. High-frequency
// messages (droppable) are skipped for a client whose queue is full; for
// anything else a client that cannot keep up is disconnected so it can
// resynchronise by reconnecting.
func (h *Hub) broadcast(msg []byte, except *client, droppable bool) {
	h.mu.RLock()
	var slow []*client
	for c := range h.clients {
		if c == except {
			continue
		}
		if !c.trySend(msg) && !droppable {
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range slow {
		h.remove(c)
	}
}

func (h *Hub) broadcastJSON(v any, except *client, droppable bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.broadcast(b, except, droppable)
}

// closeAll disconnects every client (used on shutdown).
func (h *Hub) closeAll() {
	h.mu.Lock()
	cs := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		cs = append(cs, c)
	}
	h.clients = map[*client]struct{}{}
	h.mu.Unlock()
	for _, c := range cs {
		c.close()
	}
}
