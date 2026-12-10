package udpnotify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "udp-test-secret"

func startServer(t *testing.T, addr string, configure func(*Server)) (*Server, func()) {
	t.Helper()
	s, err := Listen(addr, testSecret, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if configure != nil {
		configure(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Serve(ctx); err != nil {
			t.Error(err)
		}
	}()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return s, stop
}

func testToken(t *testing.T, user string, expires time.Time) string {
	t.Helper()
	body := jwt.RegisteredClaims{Subject: user}
	if !expires.IsZero() {
		body.ExpiresAt = jwt.NewNumericDate(expires)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, body).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func dial(t *testing.T, addr string) *net.UDPConn {
	t.Helper()
	parsed, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialUDP("udp", nil, parsed)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func readPacket(t *testing.T, c *net.UDPConn, want any) {
	t.Helper()
	wait := time.Second
	if want == nil {
		wait = 75 * time.Millisecond
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, readBuffer)
	n, err := c.Read(buf)
	if want == nil {
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("expected silence, read %q (%v)", buf[:n], err)
		}
		return
	}
	if err != nil || !decode(buf[:n], want) {
		t.Fatalf("read %q (%v)", buf[:n], err)
	}
}

func controlAck(t *testing.T, c *net.UDPConn, token string, intent Intent, expected string) {
	t.Helper()
	if err := sendControl(c, token, intent); err != nil {
		t.Fatal(err)
	}
	if expected == "" {
		readPacket(t, c, nil)
		return
	}
	var ack acknowledgement
	readPacket(t, c, &ack)
	if ack.Type != expected || ack.Seq != intent.Seq {
		t.Fatalf("ACK = %+v, want %s seq %d", ack, expected, intent.Seq)
	}
}

func readAlert(t *testing.T, c *net.UDPConn, chapter int32) {
	t.Helper()
	var alert Alert
	readPacket(t, c, &alert)
	if alert.Type != "new_chapter" || alert.Chapter != chapter {
		t.Fatalf("alert = %+v", alert)
	}
}

func TestServerDeliveryAndControlOrder(t *testing.T) {
	s, _ := startServer(t, "127.0.0.1:0", nil)
	a, b, c := dial(t, s.Addr().String()), dial(t, s.Addr().String()), dial(t, s.Addr().String())
	token, _ := auth.NewToken("reader", "reader", testSecret)
	other, _ := auth.NewToken("other", "other", testSecret)
	all := Intent{Seq: 1, Enabled: true}
	filter := Intent{Seq: 1, Enabled: true, MangaID: "manga-002"}
	controlAck(t, a, token, all, "subscribed")
	controlAck(t, a, token, all, "subscribed")
	controlAck(t, b, token, filter, "subscribed")
	controlAck(t, a, other, Intent{Seq: 2}, "")
	controlAck(t, a, testToken(t, "reader", time.Now().Add(-time.Minute)), Intent{Seq: 2}, "")
	controlAck(t, a, "invalid-token", Intent{Seq: 2}, "")
	controlAck(t, a, token, filter, "")
	s.Publish(Alert{MangaID: "manga-001", Title: "First", Chapter: 43, ReleasedAt: time.Now().UTC()})
	readAlert(t, a, 43)
	readPacket(t, a, nil)
	readPacket(t, b, nil)
	readPacket(t, c, nil)
	controlAck(t, a, token, Intent{Seq: 2}, "unsubscribed")
	controlAck(t, a, token, Intent{Seq: 2}, "unsubscribed")
	controlAck(t, a, token, all, "")
	controlAck(t, a, token, Intent{Seq: 3, Enabled: true}, "subscribed")
	controlAck(t, a, token, Intent{Seq: 2}, "")
	s.Publish(Alert{MangaID: "manga-002", Title: "Second", Chapter: 44, ReleasedAt: time.Now().UTC()})
	readAlert(t, a, 44)
	readAlert(t, b, 44)
	_ = a.Close()
	s.Publish(Alert{MangaID: "manga-002", Title: "Second", Chapter: 45, ReleasedAt: time.Now().UTC()})
	readAlert(t, b, 45)
}

func TestServerBoundsExpiryAndWriteIsolation(t *testing.T) {
	var advance atomic.Int64
	var badAddr atomic.Pointer[netip.AddrPort]
	var attempted atomic.Int32
	start := time.Now()
	s, _ := startServer(t, "127.0.0.1:0", func(s *Server) {
		s.capacity = 2
		s.now = func() time.Time { return start.Add(time.Duration(advance.Load())) }
		write := s.write
		s.write = func(packet []byte, addr netip.AddrPort) (int, error) {
			if bad := badAddr.Load(); bad != nil && addr == *bad && bytes.Contains(packet, []byte("new_chapter")) {
				attempted.Add(1)
				return 0, errors.New("injected datagram write failure")
			}
			return write(packet, addr)
		}
	})
	a, b, c := dial(t, s.Addr().String()), dial(t, s.Addr().String()), dial(t, s.Addr().String())
	long := testToken(t, "reader", start.Add(time.Hour))
	short := testToken(t, "reader", start.Add(100*time.Second))
	addr := a.LocalAddr().(*net.UDPAddr).AddrPort()
	badAddr.Store(&addr)
	intent := Intent{Seq: 1, Enabled: true}
	all := json.RawMessage("true")
	ids := make([]string, 33)
	for i := range ids {
		ids[i] = fmt.Sprintf("manga-%03d", i)
	}
	excessIDs, _ := json.Marshal(ids)
	excess, _ := json.Marshal(control{Type: "subscribe", Token: long, Seq: 1, MangaIDs: excessIDs})
	ambiguous, _ := json.Marshal(control{Type: "subscribe", Token: long, Seq: 1, MangaIDs: json.RawMessage(`["manga-001"]`), All: all})
	nullFilter, _ := json.Marshal(control{Type: "subscribe", Token: long, Seq: 1, MangaIDs: json.RawMessage("null"), All: all})
	valid, _ := json.Marshal(control{Type: "subscribe", Token: long, Seq: 1, All: all})
	for _, packet := range [][]byte{
		[]byte("{"), valid[:len(valid)-1], append(bytes.Clone(valid), []byte(" {}")...),
		append(bytes.Clone(valid), bytes.Repeat([]byte(" "), 3000)...),
		excess, ambiguous, nullFilter, bytes.Replace(valid, []byte("subscribe"), []byte("other"), 1),
	} {
		if _, err := a.Write(packet); err != nil {
			t.Fatal(err)
		}
	}
	readPacket(t, a, nil)
	controlAck(t, a, testToken(t, "reader", time.Time{}), intent, "")
	controlAck(t, a, long, intent, "subscribed")
	controlAck(t, b, short, intent, "subscribed")
	controlAck(t, c, long, intent, "")
	alert := Alert{MangaID: "manga-001", Title: "First", Chapter: 43, ReleasedAt: start.UTC()}
	s.Publish(alert)
	readAlert(t, b, 43)
	readPacket(t, a, nil)
	if attempted.Load() != 1 {
		t.Fatalf("injected failures = %d", attempted.Load())
	}
	advance.Store(int64(90 * time.Second))
	controlAck(t, a, long, intent, "subscribed")
	controlAck(t, b, short, intent, "subscribed")
	advance.Store(int64(121 * time.Second))
	badAddr.Store(nil)
	s.Publish(alert)
	readAlert(t, a, 43)
	readPacket(t, b, nil)
	controlAck(t, c, long, intent, "")
	advance.Store(int64(211 * time.Second))
	controlAck(t, c, long, intent, "subscribed")
	s.Publish(alert)
	readAlert(t, c, 43)
	readPacket(t, a, nil)
}

func TestClientTimeoutHeartbeatRestartAndLogout(t *testing.T) {
	reserved, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reserved.Close() })
	addr := reserved.LocalAddr().String()
	ctx, cancel := context.WithCancel(context.Background())
	intents, changes := make(chan Intent, 1), make(chan Update, 32)
	done := make(chan struct{})
	token := testToken(t, "reader", time.Now().Add(time.Hour))
	go func() {
		defer close(done)
		runClient(ctx, addr, token, intents, func(update Update) {
			select {
			case changes <- update:
			case <-ctx.Done():
			}
		}, clientTiming{5 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond, 90 * time.Millisecond, 160 * time.Millisecond})
	}()
	t.Cleanup(func() { cancel(); <-done })
	await := func(match func(Update) bool) Update {
		t.Helper()
		timeout := time.After(4 * time.Second)
		for {
			select {
			case update := <-changes:
				if match(update) {
					return update
				}
			case <-timeout:
				t.Fatal("missing client update")
			}
		}
	}
	state := func(want State, seq uint64) {
		await(func(u Update) bool { return u.State == want && u.Seq == seq })
	}
	intents <- Intent{Seq: 1, Enabled: true}
	state(Pending, 1)
	state(Unconfirmed, 1)
	_ = reserved.Close()
	first, stop := startServer(t, addr, nil)
	state(Subscribed, 1)
	stop()
	// The new server begins with no subscriptions. Periodic control re-registers the same socket.
	second, _ := startServer(t, first.Addr().String(), nil)
	state(Subscribed, 1)
	intent := Intent{Seq: 2, Enabled: true, MangaID: "manga-002"}
	intents <- intent
	state(Subscribed, 2)
	second.Publish(Alert{MangaID: "manga-001", Title: "Other", Chapter: 43, ReleasedAt: time.Now()})
	second.Publish(Alert{MangaID: "manga-002", Title: "Chosen", Chapter: 8, ReleasedAt: time.Now()})
	got := await(func(u Update) bool { return u.Alert != nil })
	if got.Seq != 2 || got.Alert.MangaID != intent.MangaID {
		t.Fatalf("alert = %+v", got)
	}
	intents <- Intent{Seq: 3}
	state(Off, 3)
	second.Publish(Alert{MangaID: "manga-002", Title: "Chosen", Chapter: 9, ReleasedAt: time.Now()})
	select {
	case got := <-changes:
		if got.Alert != nil {
			t.Fatalf("disabled client received %+v", got)
		}
	case <-time.After(100 * time.Millisecond):
	}
	intents <- Intent{Seq: 4, Enabled: true}
	state(Subscribed, 4)
	cancel()
	<-done
	deadline := time.Now().Add(time.Second)
	for {
		second.mu.Lock()
		var unsubscribed bool
		for _, entry := range second.entries {
			unsubscribed = entry.kind == "unsubscribe" && entry.seq == 5
		}
		second.mu.Unlock()
		if unsubscribed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("logout unsubscribe was not observed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
