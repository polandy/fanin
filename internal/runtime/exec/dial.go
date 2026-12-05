package exec

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	osexec "os/exec"
	"sync"
	"syscall"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// The stdout line limits of a dialled process; one hc snapshot line carries every terminal it lists.
const (
	dialLineStart = 64 << 10
	dialLineMax   = 8 << 20
)

// Dialer runs long-lived processes with os/exec and talks to them over stdin and stdout lines.
type Dialer struct {
	// Log receives the reader goroutine's panics and the process's end; nil means slog.Default.
	Log *slog.Logger
}

// Dial starts cmd in its own process group; the group is killed when ctx ends or the Conn is closed.
func (d Dialer) Dial(ctx context.Context, cmd runtime.Cmd) (runtime.Conn, error) {
	if len(cmd.Argv) == 0 {
		return nil, runtime.ErrEmptyArgv
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithCancel(ctx)
	c := osexec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		// A group that already exited is no error.
		if err := syscall.Kill(-c.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	c.WaitDelay = killWaitDelay
	c.Dir = cmd.Dir
	if len(cmd.Env) > 0 {
		c.Env = append(os.Environ(), cmd.Env...)
	}
	in, err := c.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("dial %q: %w", cmd.Argv[0], err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("dial %q: %w", cmd.Argv[0], err)
	}
	if err := c.Start(); err != nil {
		cancel()
		if errors.Is(err, osexec.ErrNotFound) {
			return nil, fmt.Errorf("dial %q: %w: %w", cmd.Argv[0], runtime.ErrProgramMissing, err)
		}
		return nil, fmt.Errorf("dial %q: %w", cmd.Argv[0], err)
	}
	conn := &conn{in: in, lines: make(chan string), cancel: cancel}
	safego.Go(ctx, log, func(ctx context.Context) {
		defer close(conn.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, dialLineStart), dialLineMax)
	read:
		for sc.Scan() {
			select {
			case conn.lines <- sc.Text():
			case <-ctx.Done():
				break read
			}
		}
		if err := sc.Err(); err != nil {
			log.WarnContext(ctx, "dial: stdout unreadable, killing the process", "program", cmd.Argv[0], "err", err)
		}
		closed := ctx.Err() != nil
		cancel()
		if err := c.Wait(); err != nil && !closed && !errors.Is(err, context.Canceled) {
			log.InfoContext(ctx, "dial: process ended", "program", cmd.Argv[0], "err", err)
		}
	})
	return conn, nil
}

type conn struct {
	mu     sync.Mutex
	in     io.WriteCloser
	lines  chan string
	cancel context.CancelFunc
}

func (c *conn) Send(line []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.in.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("dial: write to stdin: %w", err)
	}
	return nil
}

func (c *conn) Lines() <-chan string { return c.lines }

func (c *conn) Close() error {
	c.cancel()
	return nil
}
