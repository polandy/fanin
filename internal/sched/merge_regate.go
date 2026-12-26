package sched

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// regate reads the gate again under the lock and returns the green head the merge binds to (MG-2, MG-6, MG-12).
func (s *MergeQueue) regate(ctx context.Context, j mergeJob) (end mergeEnd, head string, stop bool) {
	if s.d.Gates == nil {
		return mergeEnd{owner: MergeErrorDetail + j.ref() + ": " + GateUnreadNote}, "", true
	}
	res, cur, err := s.host.readGate(ctx, j)
	if err == nil && cur != "" {
		if end, differs := j.otherHead(cur); differs {
			return end, "", true
		}
	}
	if err == nil {
		res, err = s.host.stickyRed(ctx, j.run.TaskID, res)
	}
	if err == nil {
		switch {
		case res.Verdict.IsGreen() && res.Draft:
			return mergeEnd{draft: true}, "", true
		case res.Verdict.IsGreen():
			return mergeEnd{}, res.Head, false
		case res.Wait == gate.WaitNoChecks && res.Head != "" && j.goHead != "":
			return mergeEnd{}, res.Head, false // the go was for this head of a Gitea PR without CI (GT-8, MG-20)
		case res.Verdict == gate.Pending:
			return mergeEnd{pending: true}, "", true
		case res.Cause == gate.CauseOwner && j.goHead != "" && j.shape == model.ShapePR:
			// The go does not cover the finding (MG-51, MG-54): the gate turn asks for one that does.
			return mergeEnd{pending: true, finding: true}, "", true
		}
		return mergeEnd{red: &res}, "", true
	}
	if _, limited := forge.RateLimitUntil(err); limited {
		return mergeEnd{pending: true, limited: true}, "", true
	}
	return mergeEnd{owner: fmt.Sprintf("%s%s: re-gate unreadable: %v", MergeErrorDetail, j.ref(), err)}, "", true
}

// otherHead compares the PR head cur with what merge j was approved for, before anything of its CI counts: a go or a
// scope check for another head ends as moved, any other merge is decided anew (SCENARIOS MG-12, MG-50).
func (j mergeJob) otherHead(cur string) (end mergeEnd, differs bool) {
	switch {
	case j.goHead != "" && cur != j.goHead, j.checkedHead != "" && cur != j.checkedHead:
		return mergeEnd{moved: true}, true
	case cur != cmp.Or(j.approvedHead, j.goHead):
		return mergeEnd{outdated: true}, true
	}
	return mergeEnd{}, false
}

// bindHeads sets the config and the heads merge j may bind to and whether its gate is read again under the lock.
func (s *MergeQueue) bindHeads(ctx context.Context, j *mergeJob) (err error) {
	id := j.run.TaskID
	if err := s.bindApproval(ctx, j); err != nil {
		return err
	}
	if j.checkedHead, err = s.host.checkedHead(ctx, j.run); err != nil {
		return err
	}
	if j.goHead != "" && j.shape != model.ShapeAnalysis {
		j.regate = true
	}
	if s.readyHead[id] == "" && !j.regate {
		s.logFor(j.p.Name, id, j.run.ID).WarnContext(ctx, "sched: merge without a green head; it re-gates first",
			"pr", j.ref())
		j.regate = true
	}
	return nil
}

// stampNoCI is res with the head the gate read set on a NOCI verdict, so the owner's go binds to it (SCENARIOS GT-8).
func (c *ciTap) stampNoCI(res gate.Result) gate.Result {
	if res.Verdict == gate.NoCI && c.ok {
		res.Head = c.pr.HeadSHA
	}
	return res
}

// policyRefusedBefore reports whether the base branch policy already refused a merge of head for task id.
func (s *MergeQueue) policyRefusedBefore(id model.TaskID, head string) bool {
	h, ok := s.policyRefused[id]
	return ok && h == head
}

// gateAnew ends merge j and takes a normal gate turn. A rate-limited merge a restart cut off keeps only a go given on
// the ready verdict of its head (SCENARIOS MG-53) and is noted, so finding its PR merged still runs the hook (SCENARIOS
// GH-107). A re-gate that met an owner finding keeps only such a go too (SCENARIOS MG-54).
func (s *MergeQueue) gateAnew(ctx context.Context, j mergeJob, end mergeEnd) error {
	id := j.run.TaskID
	cut := end.limited && j.resume == resumeMerge
	if cut {
		if err := s.noteCutMerge(ctx, j); err != nil {
			return err
		}
	}
	s.goAgain[id] = !cut && !end.finding
	if !s.goAgain[id] {
		why := unmergedEarlyGo
		if end.finding {
			why = earlyGo
		}
		if err := s.host.standGo(ctx, j, why); err != nil {
			return err
		}
	}
	return s.host.gateTurn(ctx, j.p, j.run, j.pr)
}
