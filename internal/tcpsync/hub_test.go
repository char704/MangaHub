package tcpsync

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/auth"
	"github.com/ThanhThien334/MangaHub/internal/library"
	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "local-test-secret"

func TestTCPFramingAndOriginIsolation(t *testing.T) {
	hub, address, _ := testHub(t, "127.0.0.1:0")
	alice := testToken(t, "alice")
	bob := testToken(t, "bob")
	a, aReader := testDial(t, address)
	frame, _ := json.Marshal(Message{Type: "auth", Token: alice})
	if _, err := a.Write(frame[:6]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Write(append(frame[6:], []byte("\n{\"type\":\"ping\"}\n{\"type\":\"ping\"}\n")...)); err != nil {
		t.Fatal(err)
	}
	ack := testRead(t, aReader, "auth_ok")
	if ack.UserID != "alice" || ack.SessionID == "" {
		t.Fatalf("unexpected auth acknowledgement: %+v", ack)
	}
	testRead(t, aReader, "pong")
	testRead(t, aReader, "pong")
	a2, a2Reader, second := testAuthenticate(t, address, alice)
	b, bReader, other := testAuthenticate(t, address, bob)
	if second.SessionID == ack.SessionID || other.SessionID == ack.SessionID {
		t.Fatal("sessions must have distinct IDs")
	}

	event := library.ProgressEvent{MangaID: "manga-001", EntryID: "entry-1", Chapter: 9, Version: 4}
	hub.ProgressUpdated(library.WithSessionID(context.Background(), ack.SessionID), "alice", event)
	if got := testRead(t, a2Reader, "progress_updated"); got.Payload == nil || *got.Payload != event {
		t.Fatalf("unexpected event: %+v", got.Payload)
	}
	testPing(t, a, aReader)
	testPing(t, b, bReader)

	hub.ProgressUpdated(library.WithSessionID(context.Background(), other.SessionID), "alice", event)
	testRead(t, aReader, "progress_updated")
	testRead(t, a2Reader, "progress_updated")
	testPing(t, b, bReader)
	testPing(t, a2, a2Reader)
}

func TestTCPRejectsBadTokensAndFrames(t *testing.T) {
	_, address, _ := testHub(t, "127.0.0.1:0")
	expired := tokenExpiring(t, time.Now().Add(-time.Minute))
	for _, token := range []string{"invalid", expired} {
		conn, reader := testDial(t, address)
		if err := writeMessage(conn, Message{Type: "auth", Token: token}); err != nil {
			t.Fatal(err)
		}
		testRead(t, reader, "auth_error")
	}
	for _, frame := range []string{"{bad json}\n", strings.Repeat("x", maxFrame+1) + "\n"} {
		conn, reader := testDial(t, address)
		_, _ = conn.Write([]byte(frame))
		if _, err := readMessage(reader); err == nil || isTimeout(err) {
			t.Fatalf("malformed frame did not close connection: %v", err)
		}
	}
	conn, reader, _ := testAuthenticate(t, address, testToken(t, "alice"))
	if _, err := conn.Write([]byte("{bad json}\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := readMessage(reader); err == nil || isTimeout(err) {
		t.Fatalf("malformed authenticated frame did not close connection: %v", err)
	}
}

func TestTCPEnforcesExpirationOnOpenConnection(t *testing.T) {
	_, address, _ := testHub(t, "127.0.0.1:0")
	_, reader, _ := testAuthenticate(t, address, tokenExpiring(t, time.Now().Add(2*time.Second)))
	if _, err := readMessage(reader); err == nil || isTimeout(err) {
		t.Fatalf("expired connection remained open: %v", err)
	}
}

func TestTCPShutdownAndSlowConsumerIsolation(t *testing.T) {
	hub, address, cancel := testHub(t, "127.0.0.1:0")
	_, _, slow := testAuthenticate(t, address, testToken(t, "slow"))
	_, readyReader, _ := testAuthenticate(t, address, testToken(t, "ready"))
	hub.mu.Lock()
	slowPeer := hub.users["slow"][slow.SessionID]
	hub.mu.Unlock()
	if err := slowPeer.conn.(*net.TCPConn).SetWriteBuffer(1024); err != nil {
		t.Fatal(err)
	}
	large := library.ProgressEvent{MangaID: strings.Repeat("x", 60000), EntryID: "test", Version: 2}
	started := time.Now()
	for range 128 {
		hub.ProgressUpdated(context.Background(), "slow", large)
	}
	hub.ProgressUpdated(context.Background(), "ready", library.ProgressEvent{MangaID: "manga-001", EntryID: "live", Version: 2})
	testRead(t, readyReader, "progress_updated")
	if time.Since(started) > time.Second {
		t.Fatal("slow client blocked the hub")
	}
	select {
	case <-slowPeer.done:
	case <-time.After(time.Second):
		t.Fatal("slow consumer was not disconnected")
	}
	_, unauthenticated := testDial(t, address)
	cancel()
	if _, err := readMessage(readyReader); err == nil || isTimeout(err) {
		t.Fatalf("shutdown left authenticated connection active: %v", err)
	}
	if _, err := readMessage(unauthenticated); err == nil || isTimeout(err) {
		t.Fatalf("shutdown left unauthenticated connection active: %v", err)
	}
}

func TestTCPClientReconnectAndCancellation(t *testing.T) {
	_, address, stop := testHub(t, "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	updates := make(chan ClientUpdate, 16)
	done := make(chan struct{})
	token := testToken(t, "alice")
	go func() {
		defer close(done)
		RunClient(ctx, address, token, func(update ClientUpdate) { updates <- update })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("client did not stop")
		}
	})
	waitStatus := func(want string) ClientUpdate {
		t.Helper()
		select {
		case update := <-updates:
			if update.Status != want {
				t.Fatalf("status = %q, want %q", update.Status, want)
			}
			return update
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", want)
			return ClientUpdate{}
		}
	}
	waitStatus(Connecting)
	first := waitStatus(Connected)
	stop()
	waitStatus(Reconnecting)
	_, _, _ = testHub(t, address)
	next := waitStatus(Connected)
	if next.SessionID == first.SessionID {
		t.Fatal("reconnect reused the prior session ID")
	}
}

func testHub(t *testing.T, address string) (*Hub, string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub(testSecret)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := hub.Serve(ctx, listener); err != nil {
			t.Error(err)
		}
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("hub did not shut down")
		}
	}
	t.Cleanup(stop)
	return hub, listener.Addr().String(), stop
}

func testDial(t *testing.T, addr string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	return conn, newReader(conn)
}

func testAuthenticate(t *testing.T, address, token string) (net.Conn, *bufio.Reader, Message) {
	t.Helper()
	conn, reader := testDial(t, address)
	if err := writeMessage(conn, Message{Type: "auth", Token: token}); err != nil {
		t.Fatal(err)
	}
	return conn, reader, testRead(t, reader, "auth_ok")
}

func testToken(t *testing.T, user string) string {
	t.Helper()
	token, err := auth.NewToken(user, user, testSecret)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func tokenExpiring(t *testing.T, expires time.Time) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject: "alice", ExpiresAt: jwt.NewNumericDate(expires),
	}).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func testRead(t *testing.T, reader *bufio.Reader, kind string) Message {
	t.Helper()
	got, err := readMessage(reader)
	if err != nil || got.Type != kind {
		t.Fatalf("message = %+v, err = %v, want %s", got, err, kind)
	}
	return got
}

func testPing(t *testing.T, conn net.Conn, reader *bufio.Reader) {
	t.Helper()
	if err := writeMessage(conn, Message{Type: "ping"}); err != nil {
		t.Fatal(err)
	}
	testRead(t, reader, "pong")
}

func isTimeout(err error) bool {
	netErr, ok := err.(net.Error)
	return ok && netErr.Timeout()
}
