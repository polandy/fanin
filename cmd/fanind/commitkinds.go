package main

import (
	"cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// commitKinds answers for report.RefuseCommits: only opencode workers commit without opening a PR.
func commitKinds(src config.Source) func(model.Task) (string, bool) {
	return func(task model.Task) (string, bool) {
		kind := task.WorkerKind
		if p, ok := src.Current().Project(task.Project); ok {
			kind = cmp.Or(task.WorkerKind, p.WorkerKind)
		}
		return cmp.Or(kind, runtime.KindClaude), kind == intake.KindOpencode
	}
}
