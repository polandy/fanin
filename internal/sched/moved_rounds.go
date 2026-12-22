package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// headMoved answers a merge the forge refused for a moved head (MG-36): the new head is gated again, and the
// merge.moved_rounds-th refusal in a row asks the owner instead. A move that is only fanind's own base sync (own)
// gates again without counting (MG-37).
func (s *Scheduler) headMoved(ctx context.Context, j mergeJob, carry string, own bool) error {
	id := j.run.TaskID
	if own {
		s.keepGo(id, carry)
		return s.gateTurn(ctx, j.p, j.run, j.pr)
	}
	if s.movedRounds[id]+1 >= j.p.Merge.MovedRounds {
		delete(s.movedRounds, id)
		return s.askOwner(ctx, j.p, j.run, model.StopOther, fmt.Sprintf("%s%s: the head moved in %d consecutive gate rounds; "+
			"nothing merged; retry the gate once the branch stops moving", MergeErrorDetail, j.ref(), j.p.Merge.MovedRounds))
	}
	s.movedRounds[id]++
	s.keepGo(id, carry)
	return s.gateTurn(ctx, j.p, j.run, j.pr)
}
