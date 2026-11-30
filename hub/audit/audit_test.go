package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordWritesJSONLines(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	l.now = func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) }
	l.Record("1.2.3.4:5", "term.line", 1, "ls -la")
	l.Record("1.2.3.4:5", "term.key", 1, "^C")
	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2", len(lines))
	}
	var e Event
	if err := json.Unmarshal(lines[0], &e); err != nil {
		t.Fatal(err)
	}
	if e.Action != "term.line" || e.Detail != "ls -la" || e.Chan != 1 || e.Remote != "1.2.3.4:5" {
		t.Errorf("got %+v", e)
	}
}

func TestOpenAppendsWithPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	for i := 0; i < 2; i++ {
		l, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		l.Record("r", "a", 0, "")
		l.Close()
	}
	data, _ := os.ReadFile(path)
	if n := bytes.Count(data, []byte("\n")); n != 2 {
		t.Errorf("%d lines after two opens, want 2 (append)", n)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", st.Mode().Perm())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestRecordReportsWriteFailure(t *testing.T) {
	if err := New(failWriter{}).Record("r", "a", 0, ""); err == nil {
		t.Error("write failure not reported")
	}
}
