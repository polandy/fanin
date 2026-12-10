package doctor

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
)

// preGoHost checks that a project's pre_go_check_host answers a no-op command over ssh without a prompt (GT-13). A
// project without the key gets no row.
func (d *doctor) preGoHost(ctx context.Context, p config.Project) {
	if p.PreGoCheckHost == "" {
		return
	}
	_, err := d.run(ctx, nil, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout="+hook.SSHConnectTimeoutSeconds, p.PreGoCheckHost, "true")
	if err != nil {
		d.add(CheckPreGoHost, p.Name, fmt.Errorf("pre_go_check_host %q is not reachable over ssh; fix the host or its key access: %w",
			p.PreGoCheckHost, err))
		return
	}
	d.add(CheckPreGoHost, p.Name, nil, p.PreGoCheckHost)
}
