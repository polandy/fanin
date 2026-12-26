package hostload

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

const vmStatTimeout = 10 * time.Second

// errNoCPUTicks is the answer of CPUTicks: the host ticks need a Mach call, which needs cgo.
var errNoCPUTicks = errors.New("hostload: CPU ticks are not read on macOS")

// Host is the reader of the host this binary runs on.
func Host() Reader {
	return DarwinReader{Source: darwinHost{runner: exec.Runner{}}, Statfs: statfs}
}

type darwinHost struct{ runner runtime.Runner }

func (darwinHost) Sysctl(name string) ([]byte, error) {
	b, err := unix.SysctlRaw(name)
	if err != nil {
		return nil, fmt.Errorf("sysctl %s: %w", name, err)
	}
	return b, nil
}

func (h darwinHost) VMStat(ctx context.Context) ([]byte, error) {
	res, err := h.runner.Run(ctx, runtime.Cmd{Argv: []string{"/usr/bin/vm_stat"}, Timeout: vmStatTimeout})
	if err != nil {
		return nil, fmt.Errorf("run vm_stat: %w", err)
	}
	return res.Stdout, nil
}

func (darwinHost) CPUTicks() (CPU, error) { return CPU{}, errNoCPUTicks }
