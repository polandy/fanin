// Package resultwatch watches a run directory for the result.json fallback (docs/dev/spec/worker-contract.md).
package resultwatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// DefaultEvery is how often Watch looks for result.json.
const DefaultEvery = 5 * time.Second

// ErrUnreadable is a result.json that exists but cannot be read or parsed; it is never a result.
var ErrUnreadable = errors.New("resultwatch: unreadable result.json")

// ReadFunc reads the file at path; ok is false when it does not exist. sshexec.Runner.ReadFile is the remote one.
type ReadFunc func(ctx context.Context, path string) (data []byte, ok bool, err error)

// LocalRead is the ReadFunc of a run directory on this host.
func LocalRead(_ context.Context, path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("resultwatch: read %s: %w", path, err)
	}
	return data, true, nil
}

// Read returns the run directory's result.json through read; ok is false while it does not exist. A read that fails,
// such as an unreachable host, is ErrUnreadable, never a missing or finished result.
func Read(ctx context.Context, read ReadFunc, dir string) (faninmcp.ResultFile, bool, error) {
	path := filepath.Join(dir, faninmcp.ResultFileName)
	data, ok, err := read(ctx, path)
	if err != nil {
		return faninmcp.ResultFile{}, false, fmt.Errorf("%w: %s: %w; check the run directory's permissions and the host",
			ErrUnreadable, path, err)
	}
	if !ok {
		return faninmcp.ResultFile{}, false, nil
	}
	f, err := faninmcp.ParseResultFile(data)
	if err != nil {
		return faninmcp.ResultFile{}, false, fmt.Errorf("%w: %s: %w", ErrUnreadable, path, err)
	}
	return f, true, nil
}

// Watch polls dir through read on clk every every (DefaultEvery if not above 0) until result.json appears, fails, or ctx ends.
func Watch(ctx context.Context, clk clock.Clock, read ReadFunc, dir string, every time.Duration) (faninmcp.ResultFile, error) {
	if every <= 0 {
		every = DefaultEvery
	}
	for {
		f, ok, err := Read(ctx, read, dir)
		if err != nil || ok {
			return f, err
		}
		select {
		case <-ctx.Done():
			return faninmcp.ResultFile{}, fmt.Errorf("resultwatch: watch %s: %w", dir, ctx.Err())
		case <-clk.After(every):
		}
	}
}
