// Package audit is the hub's append-only record of every action that touches
// the shell or an agent (CLAUDE.md). One JSON object per line.
package audit

import (
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"
)

// Log appends events to a writer. A nil *Log records nothing.
type Log struct {
	mu  sync.Mutex
	w   io.Writer
	c   io.Closer
	now func() time.Time
}

// Open appends to path, creating it with owner-only permissions.
func Open(path string) (*Log, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	return &Log{w: f, c: f, now: time.Now}, nil
}

// New writes to w (tests, stderr).
func New(w io.Writer) *Log { return &Log{w: w, now: time.Now} }

// Event is one audit record.
type Event struct {
	Time   time.Time `json:"t"`
	Remote string    `json:"remote"`
	Action string    `json:"action"`
	Chan   uint8     `json:"chan"`
	Detail string    `json:"detail,omitempty"`
}

// Record appends one event. The caller must not perform the action if this
// fails: an unaudited shell command is worse than a refused one.
func (l *Log) Record(remote, action string, ch uint8, detail string) error {
	if l == nil {
		return nil
	}
	b, err := json.Marshal(Event{l.now().UTC(), remote, action, ch, detail})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.w.Write(append(b, '\n'))
	return err
}

func (l *Log) Close() error {
	if l == nil || l.c == nil {
		return nil
	}
	return l.c.Close()
}
