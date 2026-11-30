package herdr

import (
	"time"

	"github.com/polandy/fanin/internal/runtime"
)

// limit is the timeout of one herdr call: the start wait of `agent start` plus the PaneTimeout.
func (r *Runtime) limit(args []string) time.Duration {
	if len(args) > 1 && args[0] == "agent" && args[1] == "start" {
		return r.cfg.StartTimeout + runtime.PaneTimeout
	}
	return runtime.PaneTimeout
}
