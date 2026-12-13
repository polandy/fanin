package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/owner"
)

// checkTokenScope tells the owner once, at gate start, when the PR changes workflow files and the forge token lacks
// the workflow scope: the merge would be refused (MG-28). A read that fails is logged; the merge path still names it.
func (s *Scheduler) checkTokenScope(ctx context.Context, p config.Project, run model.Run, r gate.Reader, t gate.Target) {
	sc, ok := r.(forge.TokenScopes)
	if !ok || s.d.Notify == nil {
		return
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		log.WarnContext(ctx, "sched: token scope not checked, PR files unreadable", "pr", t.Number, "err", err)
		return
	}
	var flows []string
	for _, f := range files {
		if strings.HasPrefix(f, forge.WorkflowDir) {
			flows = append(flows, f)
		}
	}
	if len(flows) == 0 {
		return
	}
	info, err := sc.TokenScopes(ctx)
	if err != nil {
		log.WarnContext(ctx, "sched: token scope not checked, scopes unreadable", "pr", t.Number, "err", err)
		return
	}
	if !info.Lacks(forge.ScopeWorkflow) {
		return
	}
	s.note(ctx, log, run, notify.Note{Project: p.Name, TaskID: run.TaskID, Text: fmt.Sprintf(
		"PR #%d changes %s but the forge token lacks the %s scope, so its merge will be refused; refresh the token "+
			"with the workflow scope (gh auth refresh -s workflow)", t.Number, strings.Join(flows, ", "), forge.ScopeWorkflow)})
}

// ChecksMissingHint ends the detail of a merge stopped for missing required checks (SCENARIOS GT-15, GT-16).
const ChecksMissingHint = "post them on the head, then retry the gate; fanin never force-merges"

// mergeFailDetail is the owner detail of a merge that failed; one the forge refused for a missing token scope says
// to merge it by hand (MG-27), one with missing required checks names them.
func mergeFailDetail(j mergeJob, err error) string {
	if errors.Is(err, forge.ErrTokenScope) {
		return fmt.Sprintf("%s%s: %s%v; merge it yourself, then mark done, or refresh the token with the workflow "+
			"scope and retry the gate", MergeErrorDetail, j.ref(), owner.MissingScopeMarker, err)
	}
	if errors.Is(err, forge.ErrChecksMissing) {
		return fmt.Sprintf("%s%s: %v; %s", MergeErrorDetail, j.ref(), err, ChecksMissingHint)
	}
	return fmt.Sprintf("%s%s: merge failed: %v", MergeErrorDetail, j.ref(), err)
}
