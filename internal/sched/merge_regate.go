package sched

import (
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
	res, err := s.host.readGate(ctx, j)
	if err == nil {
		res, err = s.host.stickyRed(ctx, j.run.TaskID, res)
	}
	if err == nil {
		switch {
		case res.Verdict.IsGreen() && res.Draft:
			return mergeEnd{draft: true}, "", true
		case res.Verdict.IsGreen() && j.goHead != "" && res.Head != j.goHead:
			return mergeEnd{moved: true}, "", true
		case res.Verdict.IsGreen() && j.checkedHead != "" && res.Head != j.checkedHead:
			return mergeEnd{moved: true}, "", true
		case res.Verdict.IsGreen() && j.goHead == "" && res.Head != "" && res.Head != j.readyHead:
			return mergeEnd{outdated: true}, "", true
		case res.Verdict.IsGreen():
			return mergeEnd{}, res.Head, false
		case res.Wait == gate.WaitNoChecks && res.Head != "" && j.goHead != "" && res.Head != j.goHead:
			return mergeEnd{moved: true}, "", true
		case res.Wait == gate.WaitNoChecks && res.Head != "" && j.goHead != "":
			return mergeEnd{}, res.Head, false // the go was for this head of a Gitea PR without CI (GT-8, MG-20)
		case res.Verdict == gate.Pending:
			return mergeEnd{pending: true}, "", true
		}
		return mergeEnd{red: &res}, "", true
	}
	if _, limited := forge.RateLimitUntil(err); limited {
		return mergeEnd{pending: true, limited: true}, "", true
	}
	return mergeEnd{owner: fmt.Sprintf("%s%s: re-gate unreadable: %v", MergeErrorDetail, j.ref(), err)}, "", true
}

// bindHeads sets the config and the heads merge j may bind to and whether its gate is read again under the lock.
func (s *MergeQueue) bindHeads(ctx context.Context, j *mergeJob) (err error) {
	id := j.run.TaskID
	if err := s.bindConfig(ctx, j); err != nil {
		return err
	}
	if j.checkedHead, err = s.host.checkedHead(ctx, j.run); err != nil {
		return err
	}
	if j.goHead = s.goHead[id]; j.goHead != "" {
		j.regate = true
	}
	if j.readyHead = s.readyHead[id]; j.readyHead == "" && !j.regate {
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

// gateAnew ends merge j and takes a normal gate turn. A rate-limited merge a restart cut off keeps only a go bound to
// a head and is noted, so finding its PR merged still runs the hook (SCENARIOS GH-107).
func (s *MergeQueue) gateAnew(ctx context.Context, j mergeJob, limited bool) error {
	id := j.run.TaskID
	cut := limited && j.resume == resumeMerge
	if cut {
		if err := s.noteCutMerge(ctx, j); err != nil {
			return err
		}
	}
	s.goAgain[id] = !cut || j.goHead != ""
	return s.host.gateTurn(ctx, j.p, j.run, j.pr)
}
