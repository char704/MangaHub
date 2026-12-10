package tcpsync

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/google/uuid"
)

type Hub struct {
	secret string
	mu     sync.Mutex
	closed bool
	conns  map[*peer]struct{}
	users  map[string]map[string]*peer
}

type peer struct {
	conn    net.Conn
	out     chan Message
	done    chan struct{}
	close   sync.Once
	expires time.Time
}

func NewHub(secret string) *Hub {
	return &Hub{secret: secret, conns: make(map[*peer]struct{}), users: make(map[string]map[string]*peer)}
}

func (h *Hub) Serve(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() {
		_ = listener.Close()
		h.shutdown()
	})
	var workers sync.WaitGroup
	defer func() {
		stop()
		_ = listener.Close()
		h.shutdown()
		workers.Wait()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		p := &peer{conn: conn, out: make(chan Message, queueDepth), done: make(chan struct{})}
		h.mu.Lock()
		closed := h.closed
		if !closed {
			h.conns[p] = struct{}{}
		}
		h.mu.Unlock()
		if closed {
			p.stop()
			return nil
		}
		workers.Go(func() { h.servePeer(p) })
	}
}

func (h *Hub) servePeer(p *peer) {
	var userID, sessionID string
	defer func() {
		p.stop()
		h.mu.Lock()
		delete(h.conns, p)
		delete(h.users[userID], sessionID)
		if len(h.users[userID]) == 0 {
			delete(h.users, userID)
		}
		h.mu.Unlock()
	}()

	_ = p.conn.SetDeadline(time.Now().Add(authTimeout))
	reader := newReader(p.conn)
	message, err := readMessage(reader)
	if err != nil {
		return
	}
	claims, err := auth.ParseToken(message.Token, h.secret)
	if message.Type != "auth" || err != nil || claims.ExpiresAt == nil || !time.Now().Before(claims.ExpiresAt.Time) {
		_ = writeMessage(p.conn, Message{Type: "auth_error"})
		return
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return
	}
	userID, sessionID = claims.Subject, id.String()
	p.expires = claims.ExpiresAt.Time
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if h.users[userID] == nil {
		h.users[userID] = make(map[string]*peer)
	}
	// Register before the acknowledgement so events cannot slip past the client's snapshot.
	h.users[userID][sessionID] = p
	h.mu.Unlock()
	if err := writeMessage(p.conn, Message{Type: "auth_ok", UserID: userID, SessionID: sessionID}); err != nil {
		return
	}
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer p.stop()
		p.writeLoop()
	}()
	defer func() {
		p.stop()
		<-writerDone
	}()
	for {
		_ = p.conn.SetReadDeadline(earliest(time.Now().Add(idleTimeout), p.expires))
		message, err := readMessage(reader)
		if err != nil || !time.Now().Before(p.expires) {
			return
		}
		switch message.Type {
		case "pong":
		case "ping":
			if !p.enqueue(Message{Type: "pong"}) {
				return
			}
		default:
			return
		}
	}
}

func (p *peer) writeLoop() {
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	expiry := time.NewTimer(time.Until(p.expires))
	defer expiry.Stop()
	for {
		var message Message
		select {
		case <-p.done:
			return
		case <-expiry.C:
			return
		case <-ticker.C:
			message = Message{Type: "ping"}
		case message = <-p.out:
		}
		_ = p.conn.SetWriteDeadline(earliest(time.Now().Add(writeTimeout), p.expires))
		if err := writeMessage(p.conn, message); err != nil {
			return
		}
	}
}

func (p *peer) enqueue(message Message) bool {
	select {
	case <-p.done:
		return false
	case p.out <- message:
		return true
	default:
		return false
	}
}

func (p *peer) stop() {
	p.close.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
}

func (h *Hub) shutdown() {
	h.mu.Lock()
	h.closed = true
	peers := make([]*peer, 0, len(h.conns))
	for p := range h.conns {
		peers = append(peers, p)
	}
	h.mu.Unlock()
	for _, p := range peers {
		p.stop()
	}
}

func (h *Hub) ProgressUpdated(ctx context.Context, userID string, event library.ProgressEvent) {
	h.publish(ctx, userID, Message{Type: "progress_updated", Payload: &event})
}

func (h *Hub) LibraryChanged(ctx context.Context, userID string) {
	h.publish(ctx, userID, Message{Type: "library_changed"})
}

func (h *Hub) publish(ctx context.Context, userID string, message Message) {
	h.mu.Lock()
	group := h.users[userID]
	origin := group[library.SessionID(ctx)]
	var slow []*peer
	now := time.Now()
	for _, p := range group {
		if p != origin && now.Before(p.expires) && !p.enqueue(message) {
			slow = append(slow, p)
		}
	}
	h.mu.Unlock()
	for _, p := range slow {
		p.stop()
	}
}
