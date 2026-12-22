package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// headMoved answers a merge the forge refused for a moved head (MG-36): the new head is gated again, and the
// merge.moved_rounds-th refusal in a row asks the owner instead. A move that is only fanind's own base sync (own)
// gates again without counting (MG-37).
func (s *Scheduler) headMoved(ctx context.Context, j mergeJob, carry string, own bool) error {
	id := j.run.TaskID
	delete(s.syncs, id)
	if !own {
		if asked, err := s.countMove(ctx, j.p, j.run, j.pr); asked || err != nil {
			return err
		}
	}
	s.keepGo(id, carry)
	return s.gateTurn(ctx, j.p, j.run, j.pr)
}

// countMove counts one moved head of run's task; the merge.moved_rounds-th in a row asks the owner (MG-36).
func (s *Scheduler) countMove(ctx context.Context, p config.Project, run model.Run, pr int) (asked bool, err error) {
	id := run.TaskID
	if s.movedRounds[id]+1 < p.Merge.MovedRounds {
		s.movedRounds[id]++
		return false, nil
	}
	s.forgetMoves(id)
	return true, s.giveUpMerge(ctx, p, run, false, fmt.Sprintf("%s#%s: the head moved in %d consecutive gate rounds; "+
		"nothing merged; retry the gate once the branch stops moving", MergeErrorDetail, strconv.Itoa(pr),
		p.Merge.MovedRounds))
}

// giveUpMerge asks the owner about a merge fanind gave up; the marked question frees the task's lane whatever its
// gate verdict (SCENARIOS CH-77).
func (s *Scheduler) giveUpMerge(ctx context.Context, p config.Project, run model.Run, retryable bool,
	detail string) error {
	attrs := model.Attrs{model.AttrMergeGivenUp: model.AttrTrue}
	if retryable {
		attrs[model.AttrRetryable] = model.AttrTrue
	}
	return s.askOwnerAttrs(ctx, p, run, attrs, fixedDetail(detail))
}

// forgetMoves drops the counted moves and the remembered base sync of task id.
func (s *MergeQueue) forgetMoves(id model.TaskID) {
	delete(s.movedRounds, id)
	delete(s.syncs, id)
}
