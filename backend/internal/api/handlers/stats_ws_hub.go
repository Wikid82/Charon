package handlers

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/coder/websocket"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/services"
)

const statsWSWriteBuffer = 64

// statsWSClient represents a single connected WebSocket client.
//
// ctx is cancelled when the client is closed. Cancelling it closes the
// connection, which unblocks any write that is stalled on a slow peer.
type statsWSClient struct {
	conn      *websocket.Conn
	send      chan []byte
	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
}

// newStatsWSClient wraps conn for registration with a StatsWSHub.
func newStatsWSClient(conn *websocket.Conn) *statsWSClient {
	ctx, cancel := context.WithCancel(context.Background())
	return &statsWSClient{
		conn:   conn,
		send:   make(chan []byte, statsWSWriteBuffer),
		ctx:    ctx,
		cancel: cancel,
	}
}

func (c *statsWSClient) close() {
	c.closeOnce.Do(func() {
		close(c.send)
		c.cancel()
	})
}

// StatsWSHub manages WebSocket clients for real-time stats push messages.
// It implements services.BroadcastHub.
type StatsWSHub struct {
	mu         sync.RWMutex
	clients    map[*statsWSClient]struct{}
	broadcast  chan services.StatsPushMessage
	register   chan *statsWSClient
	unregister chan *statsWSClient
}

// NewStatsWSHub creates a new StatsWSHub ready to Run.
func NewStatsWSHub() *StatsWSHub {
	return &StatsWSHub{
		clients:    make(map[*statsWSClient]struct{}),
		broadcast:  make(chan services.StatsPushMessage, 64),
		register:   make(chan *statsWSClient, 16),
		unregister: make(chan *statsWSClient, 16),
	}
}

// Broadcast implements services.BroadcastHub.
// It is safe to call from any goroutine; the message is queued non-blocking.
func (h *StatsWSHub) Broadcast(msg services.StatsPushMessage) {
	select {
	case h.broadcast <- msg:
	default:
		logger.Log().Warn("StatsWSHub broadcast channel full — message dropped")
	}
}

// Run processes registrations and broadcasts until ctx is cancelled.
// Start as a goroutine: go hub.Run(ctx)
func (h *StatsWSHub) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			h.mu.Lock()
			for client := range h.clients {
				client.close()
				delete(h.clients, client)
			}
			h.mu.Unlock()
			return

		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = struct{}{}
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				client.close()
			}
			h.mu.Unlock()

		case msg := <-h.broadcast:
			payload, err := json.Marshal(msg)
			if err != nil {
				logger.Log().WithError(err).Error("StatsWSHub: failed to marshal broadcast message")
				continue
			}

			h.mu.RLock()
			for client := range h.clients {
				select {
				case client.send <- payload:
				default:
					// Non-blocking: drop to slow clients.
					logger.Log().Warn("StatsWSHub: slow client dropped message")
				}
			}
			h.mu.RUnlock()
		}
	}
}

// ServeClient registers an upgraded client with the hub.
// It blocks until the client disconnects. Call from a Gin handler.
func (h *StatsWSHub) ServeClient(c *statsWSClient) {
	h.register <- c

	// Writer goroutine: forwards hub messages to the WebSocket connection.
	go func() {
		for payload := range c.send {
			if err := c.conn.Write(c.ctx, websocket.MessageText, payload); err != nil {
				break
			}
		}
		_ = c.conn.Close(websocket.StatusNormalClosure, "")
	}()

	// Reader loop: detects client disconnect.
	for {
		if _, _, err := c.conn.Read(c.ctx); err != nil {
			break
		}
	}

	h.unregister <- c
}
