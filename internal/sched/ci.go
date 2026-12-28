package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ciTap keeps the last PR the gate read, so its checks are stored with no forge call of their own (SCENARIOS CI-1).
type ciTap struct {
	gate.Reader
	pr forge.PR
	ok bool
	// stopped are the runs fanind cancelled on the PR's heads; the gate reads what they left as pending.
	stopped gate.StoppedHeads
}

// held is the read PR with the checks as the gate judges them (SCENARIOS GH-123).
func (c *ciTap) held() forge.PR {
	pr := c.pr
	pr.Checks = c.stopped.Hold(pr.HeadSHA, pr.Checks)
	return pr
}

func (c *ciTap) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	pr, err := c.Reader.PR(ctx, repo, n)
	if err == nil {
		c.pr, c.ok = pr, true
	}
	return pr, err
}

// File forwards the repo file read, so the gate still reads the owner-path list (QL-16).
func (c *ciTap) File(ctx context.Context, repo, ref, p string) ([]byte, error) {
	return readFile(ctx, c.Reader, repo, ref, p)
}

// Patches forwards the diff read, so the guard still sees a forge that offers diffs.
func (c *ciTap) Patches(ctx context.Context, repo string, n int) ([]forge.FilePatch, error) {
	p, ok := c.Reader.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs", gate.ErrUnreadable, repo)
	}
	return p.Patches(ctx, repo, n)
}

// Runs forwards the workflow run read; a forge without runs reports none, as gate.Read does for it.
func (c *ciTap) Runs(ctx context.Context, repo, sha string) (forge.RunState, error) {
	r, ok := c.Reader.(forge.RunReader)
	if !ok {
		return forge.RunState{}, nil
	}
	return r.Runs(ctx, repo, sha)
}

// observation is what the tapped read saw on the PR; ok is false when no read succeeded.
func (c *ciTap) observation(project string, task model.TaskID) (model.CIObservation, bool) {
	if !c.ok {
		return model.CIObservation{}, false
	}
	obs := model.CIObservation{Project: project, TaskID: task, PR: c.pr.Number, Head: c.pr.HeadSHA, Title: c.pr.Title}
	for _, ch := range c.held().Checks {
		if r, ok := ciRunOf(ch); ok {
			obs.Runs = append(obs.Runs, r)
		}
	}
	return obs, obs.PR > 0 && obs.Head != ""
}

// ciRunOf is the stored run of a completed CI check; fanin's own statuses, pending, skipped and expected checks and
// a check without a finish time are none.
func ciRunOf(c forge.Check) (model.CIRun, bool) {
	if c.Expected || c.UpdatedAt.IsZero() || c.Name == gate.ReviewContext || c.Name == gate.VerifyContext ||
		c.Name == gate.ClashContext {
		return model.CIRun{}, false
	}
	var concl model.CIConclusion
	switch c.State {
	case forge.CheckSuccess:
		concl = model.CIConclusionSuccess
	case forge.CheckFailure:
		concl = model.CIConclusionFailure
	case forge.CheckCancelled:
		concl = model.CIConclusionCancelled
	default:
		return model.CIRun{}, false
	}
	r := model.CIRun{Check: c.Name, Conclusion: concl, Reason: model.ClassifyCI(c.Name, concl), Branch: model.CIBranchPR,
		StartedAt: c.StartedAt, FinishedAt: c.UpdatedAt}
	if !c.StartedAt.IsZero() && !c.UpdatedAt.Before(c.StartedAt) {
		r.Duration = c.UpdatedAt.Sub(c.StartedAt)
	}
	return r, true
}

// recordCI notes the PR text and stores the CI runs a gate read saw; a failed write is logged and never changes the verdict (SCENARIOS CI-5).
func (s *Scheduler) recordCI(ctx context.Context, p config.Project, run model.Run, tap *ciTap) {
	s.noteText(run.TaskID, tap)
	obs, ok := tap.observation(p.Name, run.TaskID)
	if !ok {
		return
	}
	pending, err := s.d.Store.CIPending(ctx, obs)
	if err == nil && pending {
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.RecordCI(ctx, obs) })
	}
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: CI runs not stored", "pr", obs.PR, "err", err)
	}
}

// stampRed is the step's result with the head and failed checks of the PR the gate read set on a final CI red.
func (c *ciTap) stampRed(step gate.Step) gate.Result {
	res := step.Result
	if !step.Final || step.Err != nil || res.Verdict != gate.Red || res.Cause != gate.CauseCI || !c.ok {
		return res
	}
	res.Head = c.pr.HeadSHA
	for _, ch := range gate.OwnChecks(forge.LatestPerCheck(c.held().Checks)) {
		if ch.Name != gate.ReviewContext && ch.Name != gate.ClashContext && (ch.State == forge.CheckFailure || ch.State == forge.CheckCancelled) {
			res.Failed = append(res.Failed, ch.Name)
		}
	}
	return res
}
