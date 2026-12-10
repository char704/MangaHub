package udpnotify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ThanhThien334/MangaHub/internal/auth"
)

const (
	maxPacket = 2048
	// Read a complete UDP datagram, including on platforms that report truncation as an error.
	readBuffer   = 65536
	ttl          = 120 * time.Second
	writeTimeout = 100 * time.Millisecond
)

type Alert struct {
	Type       string    `json:"type"`
	MangaID    string    `json:"manga_id"`
	Title      string    `json:"title"`
	Chapter    int32     `json:"chapter"`
	ReleasedAt time.Time `json:"released_at"`
}

type control struct {
	Type     string          `json:"type"`
	Token    string          `json:"token"`
	Seq      uint64          `json:"seq"`
	All      json.RawMessage `json:"all,omitempty"`
	MangaIDs json.RawMessage `json:"manga_ids,omitempty"`
}

type acknowledgement struct {
	Type string `json:"type"`
	Seq  uint64 `json:"seq"`
}

type subscription struct {
	user        string
	seq         uint64
	kind        string
	ids         []string
	retainUntil time.Time
	tokenExpiry time.Time
}

type Server struct {
	conn     *net.UDPConn
	secret   string
	logger   *slog.Logger
	queue    chan Alert
	done     chan struct{}
	now      func() time.Time
	capacity int
	mu       sync.Mutex
	entries  map[netip.AddrPort]subscription
	writeMu  sync.Mutex
	write    func([]byte, netip.AddrPort) (int, error)
}

func Listen(address, secret string, logger *slog.Logger) (*Server, error) {
	addr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, err
	}
	return &Server{
		conn: conn, secret: secret, logger: logger, queue: make(chan Alert, 64),
		done: make(chan struct{}), now: time.Now, capacity: 1024,
		entries: make(map[netip.AddrPort]subscription), write: conn.WriteToUDPAddrPort,
	}, nil
}

func (s *Server) Addr() net.Addr { return s.conn.LocalAddr() }

func (s *Server) Publish(alert Alert) {
	alert.Type = "new_chapter"
	select {
	case <-s.done:
		return
	default:
	}
	select {
	case s.queue <- alert:
	default:
		// A full queue drops an announcement without delaying the release.
	}
}

func (s *Server) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-ticker.C:
				s.mu.Lock()
				s.prune(s.now())
				s.mu.Unlock()
			case alert := <-s.queue:
				s.broadcast(ctx, alert)
			}
		}
	}()
	defer func() {
		close(s.done)
		cancel()
		stop()
		_ = s.conn.Close()
		<-workerDone
	}()

	buffer := make([]byte, readBuffer)
	for {
		n, addr, err := s.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.handle(buffer[:n], addr)
	}
}

func decode(packet []byte, value any) bool {
	if len(packet) > maxPacket {
		return false
	}
	packet = bytes.TrimSpace(packet)
	if len(packet) == 0 || packet[0] != '{' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(packet))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value) == nil && decoder.Decode(new(any)) == io.EOF
}

func validID(id string) bool {
	return id != "" && len(id) <= 64 && strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func (s *Server) handle(packet []byte, addr netip.AddrPort) {
	var c control
	if !decode(packet, &c) || c.Seq == 0 {
		return
	}
	ack := "subscribed"
	var ids []string
	switch c.Type {
	case "subscribe":
		if c.All != nil {
			if string(c.All) != "true" || c.MangaIDs != nil {
				return
			}
		} else if json.Unmarshal(c.MangaIDs, &ids) != nil || len(ids) == 0 || len(ids) > 32 {
			return
		}
		slices.Sort(ids)
		for i, id := range ids {
			if !validID(id) || (i > 0 && id == ids[i-1]) {
				return
			}
		}
	case "unsubscribe":
		if c.All != nil || c.MangaIDs != nil {
			return
		}
		ack = "unsubscribed"
	default:
		return
	}
	now := s.now()
	claims, err := auth.ParseToken(c.Token, s.secret)
	if err != nil || len(claims.Subject) > 128 || claims.ExpiresAt == nil || !now.Before(claims.ExpiresAt.Time) {
		return
	}
	entry := subscription{
		user: claims.Subject, seq: c.Seq, kind: c.Type, ids: ids,
		retainUntil: now.Add(ttl), tokenExpiry: claims.ExpiresAt.Time,
	}
	if s.accept(addr, entry, now) {
		packet, _ := json.Marshal(acknowledgement{Type: ack, Seq: c.Seq})
		s.send(packet, addr)
	}
}

func (s *Server) accept(addr netip.AddrPort, next subscription, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(now)
	old, exists := s.entries[addr]
	if !exists && len(s.entries) >= s.capacity {
		return false
	}
	if exists && (old.user != next.user || next.seq < old.seq ||
		(next.seq == old.seq && (old.kind != next.kind || !slices.Equal(old.ids, next.ids)))) {
		return false
	}
	s.entries[addr] = next
	return true
}

func (s *Server) prune(now time.Time) {
	for addr, entry := range s.entries {
		if !now.Before(entry.retainUntil) {
			delete(s.entries, addr)
		}
	}
}

func (s *Server) broadcast(ctx context.Context, alert Alert) {
	packet, err := json.Marshal(alert)
	if err != nil || len(packet) > maxPacket {
		return
	}
	now := s.now()
	s.mu.Lock()
	s.prune(now)
	targets := make([]netip.AddrPort, 0, len(s.entries))
	for addr, sub := range s.entries {
		if sub.kind == "subscribe" && now.Before(sub.tokenExpiry) &&
			(len(sub.ids) == 0 || slices.Contains(sub.ids, alert.MangaID)) {
			targets = append(targets, addr)
		}
	}
	s.mu.Unlock()
	for _, addr := range targets {
		if ctx.Err() != nil {
			return
		}
		s.send(packet, addr)
	}
}

func (s *Server) send(packet []byte, addr netip.AddrPort) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := s.write(packet, addr); err != nil {
		s.logger.Debug("UDP notification write failed", "error", err)
	}
}
