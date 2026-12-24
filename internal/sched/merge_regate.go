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
		return mergeEnd{pending: true}, "", true // the gate read defers, the merge follows the green
	}
	return mergeEnd{owner: fmt.Sprintf("%s%s: re-gate unreadable: %v", MergeErrorDetail, j.ref(), err)}, "", true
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
