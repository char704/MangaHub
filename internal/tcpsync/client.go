package tcpsync

import (
	"context"
	"net"
	"time"
)

const (
	Connecting   = "CONNECTING"
	Connected    = "CONNECTED"
	Reconnecting = "RECONNECTING"
	Offline      = "OFFLINE"
)

type ClientUpdate struct {
	Status    string
	SessionID string
	Message   Message
}

// RunClient owns the socket until ctx is canceled or the server rejects the credentials.
func RunClient(ctx context.Context, address, token string, notify func(ClientUpdate)) {
	if ctx.Err() != nil {
		return
	}
	notify(ClientUpdate{Status: Connecting})
	delay := time.Second
	for ctx.Err() == nil {
		authenticated, rejected := clientConnection(ctx, address, token, notify)
		if ctx.Err() != nil {
			return
		}
		if rejected {
			notify(ClientUpdate{Status: Offline})
			return
		}
		notify(ClientUpdate{Status: Reconnecting})
		if authenticated {
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(2*delay, 15*time.Second)
	}
}

func clientConnection(ctx context.Context, address, token string, notify func(ClientUpdate)) (authenticated, rejected bool) {
	dialer := net.Dialer{Timeout: authTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false, false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	_ = conn.SetDeadline(time.Now().Add(authTimeout))
	if err := writeMessage(conn, Message{Type: "auth", Token: token}); err != nil {
		return false, false
	}
	reader := newReader(conn)
	message, err := readMessage(reader)
	if err != nil {
		return false, false
	}
	if message.Type == "auth_error" {
		return false, true
	}
	if message.Type != "auth_ok" || message.UserID == "" || message.SessionID == "" {
		return false, false
	}
	notify(ClientUpdate{Status: Connected, SessionID: message.SessionID})
	for {
		_ = conn.SetReadDeadline(time.Now().Add(idleTimeout))
		message, err := readMessage(reader)
		if err != nil {
			return true, false
		}
		switch message.Type {
		case "ping":
			_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := writeMessage(conn, Message{Type: "pong"}); err != nil {
				return true, false
			}
		case "progress_updated":
			if message.Payload != nil {
				notify(ClientUpdate{Message: message})
			}
		case "library_changed":
			notify(ClientUpdate{Message: message})
		}
	}
}
