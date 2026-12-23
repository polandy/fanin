package review

import (
	"slices"

	"github.com/polandy/fanin/internal/runtime"
)

var lfsEnv = []string{LFSSkipEnv}

// env is the environment of the review's claude process.
func (r Request) env() []string { return slices.Concat(lfsEnv, runtime.ClaudeTempEnv(r.TempDir)) }
