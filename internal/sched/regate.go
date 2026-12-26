package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// readGate reads the gate for the job; the gate was green before, so its advisory wait is used up (GH-23). head is the
// PR head it read whatever the answer, "" when none was read (SCENARIOS MG-50).
func (s *GateControl) readGate(ctx context.Context, j mergeJob) (res gate.Result, head string, err error) {
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		return gate.Result{}, "", err
	}
	covers := j.goHead != ""
	// An analysis PR's go covers no owner finding: its question names none.
	if covers && j.shape != model.ShapeAnalysis {
		if covers, err = s.goCovers(ctx, j.run.TaskID); err != nil {
			return gate.Result{}, "", err
		}
		target.GuardGo = covers
	}
	tap := &ciTap{Reader: r}
	r = tap
	res, err = gate.Read(ctx, r, target)
	if err == nil && res.Wait == gate.WaitAdvisory {
		target.AdvisoryDone = true
		res, err = gate.Read(ctx, r, target)
	}
	if err == nil && covers && res.Wait == gate.WaitNoChecks && target.Kind == forge.KindGitea {
		res, err = noChecksHead(ctx, r, target, res)
	}
	return res, tap.pr.HeadSHA, err
}

// noChecksHead names the head of a Gitea PR without CI that a read still finds without checks, the head the go
// on its NOCI verdict merges (SCENARIOS GT-8, MG-20).
func noChecksHead(ctx context.Context, r gate.Reader, target gate.Target, res gate.Result) (gate.Result, error) {
	pr, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil {
		return gate.Result{}, fmt.Errorf("%w: head of %s#%d: %w", gate.ErrUnreadable, target.Repo, target.Number, err)
	}
	if gate.Gitea(pr, target).Wait == gate.WaitNoChecks {
		res.Head = pr.HeadSHA
	}
	return res, nil
}

// greenVerdict is the verdict record of a green res on target; the caller sets its summary and readiness.
func greenVerdict(target gate.Target, res gate.Result) model.GateVerdict {
	return model.GateVerdict{Gate: string(target.Kind), State: model.VerdictGreen, PR: target.Number,
		Repo: target.Repo, Head: res.Head, Reviewer: res.Reviewer}
}
