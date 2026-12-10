package tcpsync

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/library"
)

const (
	maxFrame     = 64 * 1024
	queueDepth   = 32
	authTimeout  = 5 * time.Second
	writeTimeout = 5 * time.Second
	heartbeat    = 30 * time.Second
	idleTimeout  = 90 * time.Second
)

type Message struct {
	Type      string                 `json:"type"`
	Token     string                 `json:"token,omitempty"`
	UserID    string                 `json:"user_id,omitempty"`
	SessionID string                 `json:"session_id,omitempty"`
	Payload   *library.ProgressEvent `json:"payload,omitempty"`
}

func newReader(r io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(r, maxFrame+2)
}

func readMessage(r *bufio.Reader) (Message, error) {
	var message Message
	frame, err := r.ReadSlice('\n')
	if err != nil {
		return message, err
	}
	frame = bytes.TrimSuffix(frame[:len(frame)-1], []byte{'\r'})
	if len(frame) > maxFrame {
		return message, errors.New("TCP frame exceeds 64 KiB")
	}
	if err := json.Unmarshal(frame, &message); err != nil {
		return Message{}, err
	}
	return message, nil
}

func writeMessage(w io.Writer, message Message) error {
	frame, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(frame) > maxFrame {
		return errors.New("TCP frame exceeds 64 KiB")
	}
	frame = append(frame, '\n')
	n, err := w.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	return err
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
