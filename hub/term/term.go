// Package term runs a shell on a PTY behind a VT emulator and turns the
// emulator's screen into protocol cells (docs/PROTOCOL.md §4). The PSP never
// sees escape sequences or UTF-8: only font-atlas bytes and palette indices.
package term

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/hinshun/vt10x"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// Config describes the shell to start.
type Config struct {
	Command []string // argv; defaults to $SHELL (or /bin/sh) as a login shell
	Dir     string   // working directory; defaults to $HOME
	Env     []string // extra environment ("K=V"); TERM is always set
	Cols    int      // grid size; at most 60 x 34 (the PSP's grid)
	Rows    int
}

// Session is one shell. Its methods are safe for concurrent use.
type Session struct {
	cols, rows int
	cmd        *exec.Cmd
	ptmx       *os.File
	vt         vt10x.Terminal

	mu      sync.Mutex
	dirty   chan struct{} // receives a token when the screen changes
	done    chan struct{} // closed when the shell's output ends
	waitErr error
	closed  bool
}

// Start launches the shell.
func Start(cfg Config) (*Session, error) {
	if cfg.Cols <= 0 || cfg.Rows <= 0 || cfg.Cols > 60 || cfg.Rows > 34 {
		return nil, errors.New("term: size must be within 60x34")
	}
	argv := cfg.Command
	if len(argv) == 0 {
		sh := os.Getenv("SHELL")
		if sh == "" {
			sh = "/bin/sh"
		}
		argv = []string{sh, "-l"}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cfg.Dir
	if cmd.Dir == "" {
		cmd.Dir, _ = os.UserHomeDir()
	}
	cmd.Env = append(os.Environ(), cfg.Env...)
	// vt10x emulates an xterm subset; programs that ask terminfo get sequences it understands.
	cmd.Env = append(cmd.Env, "TERM=xterm", "COLORTERM=")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cfg.Cols), Rows: uint16(cfg.Rows)})
	if err != nil {
		return nil, err
	}
	s := &Session{
		cols: cfg.Cols, rows: cfg.Rows, cmd: cmd, ptmx: ptmx,
		dirty: make(chan struct{}, 1), done: make(chan struct{}),
	}
	// The emulator answers terminal queries (cursor position, device
	// attributes) by writing to the PTY, like a real terminal.
	s.vt = vt10x.New(vt10x.WithSize(cfg.Cols, cfg.Rows), vt10x.WithWriter(ptmx))
	go s.pump()
	return s, nil
}

// pump feeds PTY output to the emulator until the shell exits.
func (s *Session) pump() {
	buf := make([]byte, 4096)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			s.vt.Write(buf[:n])
			select {
			case s.dirty <- struct{}{}:
			default:
			}
		}
		if err != nil {
			break
		}
	}
	err := s.cmd.Wait()
	s.mu.Lock()
	s.waitErr = err
	s.mu.Unlock()
	close(s.done)
}

// Dirty receives a value after the screen has changed (coalesced: one value
// stands for any number of changes).
func (s *Session) Dirty() <-chan struct{} { return s.dirty }

// Done is closed when the shell has exited.
func (s *Session) Done() <-chan struct{} { return s.done }

// Size returns the grid size.
func (s *Session) Size() (cols, rows int) { return s.cols, s.rows }

// Snapshot copies the current screen into cells (len cols*rows) and returns
// the cursor.
func (s *Session) Snapshot(cells []proto.Cell) proto.Cursor {
	s.vt.Lock()
	defer s.vt.Unlock()
	for y := 0; y < s.rows; y++ {
		for x := 0; x < s.cols; x++ {
			cells[y*s.cols+x] = cellFromGlyph(s.vt.Cell(x, y))
		}
	}
	c := s.vt.Cursor()
	col, row := clamp(c.X, s.cols-1), clamp(c.Y, s.rows-1)
	return proto.Cursor{Col: uint8(col), Row: uint8(row), Visible: s.vt.CursorVisible()}
}

func clamp(v, hi int) int { return max(0, min(v, hi)) }

// Line writes a line of input followed by Enter (INPUT_LINE).
func (s *Session) Line(text string) error {
	_, err := s.write(append([]byte(text), '\r'))
	return err
}

// Key writes one key press (INPUT_KEY). Unknown keys are ignored.
func (s *Session) Key(key, mods uint8) error {
	s.vt.Lock()
	appCursor := s.vt.Mode()&vt10x.ModeAppCursor != 0
	s.vt.Unlock()
	b := KeyBytes(key, mods, appCursor)
	if len(b) == 0 {
		return nil
	}
	_, err := s.write(b)
	return err
}

func (s *Session) write(b []byte) (int, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	return s.ptmx.Write(b)
}

// Close hangs up the shell (SIGHUP via the PTY), kills it if needed, and
// waits for it to exit.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.done
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.ptmx.Close() // the kernel sends SIGHUP to the shell's session
	select {
	case <-s.done:
	case <-time.After(time.Second):
		if s.cmd.Process != nil {
			syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL) // the shell leads its own process group
			s.cmd.Process.Kill()
		}
		<-s.done
	}
	return nil
}
