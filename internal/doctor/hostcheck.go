package doctor

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
)

// ErrHostCheckFailed matches a host_check that ran and did not pass; any other error of RunHostCheck is no verdict.
var ErrHostCheckFailed = errors.New("host_check failed")

// RunHostCheck runs p's host_check on host through r, the runner of that host: in the host's workdir, on this host in
// the project's path. line is the first output line, or what went wrong when there is none.
func RunHostCheck(ctx context.Context, r runtime.Runner, cfg config.Config, p config.Project, host string) (line string, err error) {
	dir := p.Path
	if host != config.HostLocal {
		dir = cfg.Hosts[host].Workdir
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{shell, "-c", p.HostCheck}, Dir: dir, Timeout: HostCheckTimeout})
	if err == nil {
		return firstLine(string(res.Stdout)), nil
	}
	line = failureLine(res, err)
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code != sshexec.ExitConnect {
		return line, fmt.Errorf("%w: %w", ErrHostCheckFailed, err)
	}
	return line, err
}
