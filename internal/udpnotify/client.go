package udpnotify

import (
	"context"
	"encoding/json"
	"net"
	"time"
)

type Intent struct {
	Seq     uint64
	Enabled bool
	MangaID string
}

type State string

const (
	Off         State = "OFF"
	Pending     State = "PENDING"
	Subscribed  State = "SUBSCRIBED"
	Unconfirmed State = "UNCONFIRMED"
	Offline     State = "OFFLINE"
)

type Update struct {
	Seq   uint64
	State State
	Alert *Alert
}

type clientTiming struct {
	poll, firstRetry, lastRetry, timeout, heartbeat time.Duration
}

func RunClient(ctx context.Context, address, token string, intents <-chan Intent, notify func(Update)) {
	runClient(ctx, address, token, intents, notify, clientTiming{
		poll: 50 * time.Millisecond, firstRetry: 750 * time.Millisecond, lastRetry: 2250 * time.Millisecond,
		timeout: 3 * time.Second, heartbeat: 60 * time.Second,
	})
}

func runClient(ctx context.Context, address, token string, intents <-chan Intent, notify func(Update), timing clientTiming) {
	var current Intent
	var conn net.Conn
	defer func() {
		if conn != nil {
			if current.Enabled {
				_ = sendControl(conn, token, Intent{Seq: current.Seq + 1})
			}
			_ = conn.Close()
		}
	}()
	buffer := make([]byte, readBuffer)
	ticker := time.NewTicker(timing.poll)
	defer ticker.Stop()
	var sentAt, heartbeatAt time.Time
	var attempts int
	var state State
	report := func(next State) {
		state = next
		notify(Update{Seq: current.Seq, State: next})
	}
	send := func() {
		attempts++
		if err := sendControl(conn, token, current); err != nil && current.Enabled {
			report(Offline)
		}
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case intent, ok := <-intents:
			if !ok {
				return
			}
			if intent.Seq <= current.Seq {
				continue
			}
			current = intent
			sentAt = time.Now()
			heartbeatAt = sentAt.Add(timing.heartbeat)
			attempts = 0
			if current.Enabled {
				report(Pending)
			} else {
				report(Off)
			}
		case <-ticker.C:
		}
		if current.Seq == 0 {
			continue
		}
		if current.Enabled && !time.Now().Before(heartbeatAt) {
			sentAt = time.Now()
			heartbeatAt = sentAt.Add(timing.heartbeat)
			attempts = 0
		}
		if !sentAt.IsZero() {
			elapsed := time.Since(sentAt)
			switch {
			case elapsed >= timing.timeout:
				sentAt = time.Time{}
				if current.Enabled && state != Offline {
					report(Unconfirmed)
				}
			case attempts == 0 || (attempts == 1 && elapsed >= timing.firstRetry) ||
				(attempts == 2 && elapsed >= timing.lastRetry):
				if conn == nil && current.Enabled {
					dialer := net.Dialer{Timeout: timing.timeout}
					conn, _ = dialer.DialContext(ctx, "udp", address)
				}
				if conn == nil {
					attempts++
					if current.Enabled {
						report(Offline)
					}
				} else {
					send()
				}
			}
		}
		if conn == nil {
			continue
		}
		_ = conn.SetReadDeadline(time.Now().Add(timing.poll))
		n, err := conn.Read(buffer)
		if err != nil {
			// A disconnected peer can yield an ICMP error. Keep the socket for re-registration.
			continue
		}
		var ack acknowledgement
		if !sentAt.IsZero() && decode(buffer[:n], &ack) && ack.Seq == current.Seq {
			if current.Enabled && ack.Type == "subscribed" {
				sentAt = time.Time{}
				report(Subscribed)
			} else if !current.Enabled && ack.Type == "unsubscribed" {
				sentAt = time.Time{}
			}
		}
		var alert Alert
		if current.Enabled && state == Subscribed && decode(buffer[:n], &alert) &&
			alert.Type == "new_chapter" && validID(alert.MangaID) && alert.Title != "" &&
			alert.Chapter > 0 && !alert.ReleasedAt.IsZero() &&
			(current.MangaID == "" || current.MangaID == alert.MangaID) {
			notify(Update{Seq: current.Seq, Alert: &alert})
		}
	}
}

func sendControl(conn net.Conn, token string, intent Intent) error {
	message := control{Type: "unsubscribe", Token: token, Seq: intent.Seq}
	if intent.Enabled {
		message.Type = "subscribe"
		if intent.MangaID == "" {
			message.All = json.RawMessage("true")
		} else {
			message.MangaIDs, _ = json.Marshal([]string{intent.MangaID})
		}
	}
	packet, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err = conn.Write(packet)
	return err
}
