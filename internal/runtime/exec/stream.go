package exec

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	osexec "os/exec"
	"syscall"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// The stdout line limits of a stream; one hc snapshot line carries every terminal it lists.
const (
	streamLineStart = 64 << 10
	streamLineMax   = 8 << 20
)

// Streamer runs long-lived commands with os/exec and hands their stdout over line by line.
type Streamer struct {
	// Log receives the reader goroutine's panics and the process's end; nil means slog.Default.
	Log *slog.Logger
	// Secrets are the variable names no child gets, unless a Cmd allows one for its call.
	Secrets []string
}

// Stream starts cmd in its own process group; the group is killed when ctx ends. The channel closes once the
// process has ended and its stdout is read; cmd.Timeout is not used.
func (s Streamer) Stream(ctx context.Context, cmd runtime.Cmd) (<-chan string, error) {
	if len(cmd.Argv) == 0 {
		return nil, runtime.ErrEmptyArgv
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	c := osexec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = killWaitDelay
	c.Dir = cmd.Dir
	c.Env = cmd.Environ(os.Environ(), s.Secrets)
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stream %q: %w", cmd.Argv[0], err)
	}
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("stream %q: %w", cmd.Argv[0], err)
	}
	lines := make(chan string)
	safego.Go(ctx, log, func(ctx context.Context) {
		defer close(lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, streamLineStart), streamLineMax)
	read:
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				break read
			}
		}
		if err := sc.Err(); err != nil {
			log.WarnContext(ctx, "stream: stdout unreadable, killing the stream", "program", cmd.Argv[0], "err", err)
			if kerr := syscall.Kill(-c.Process.Pid, syscall.SIGKILL); kerr != nil {
				log.WarnContext(ctx, "stream: kill failed", "program", cmd.Argv[0], "err", kerr)
			}
		}
		if err := c.Wait(); err != nil && ctx.Err() == nil {
			log.InfoContext(ctx, "stream: process ended", "program", cmd.Argv[0], "err", err)
		}
	})
	return lines, nil
}
