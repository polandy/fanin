package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// headMoved answers a merge the forge refused for a moved head (MG-36): the new head is gated again, and the
// merge.moved_rounds-th refusal in a row asks the owner instead. A move that is only fanind's own base sync
// (end.own) gates again without counting (MG-37). A standing go is judged when the new head is green (MG-43).
func (s *Scheduler) headMoved(ctx context.Context, j mergeJob, end mergeEnd) error {
	id := j.run.TaskID
	delete(s.syncs, id)
	s.madeMerge(id, end.made)
	if !end.own {
		if asked, err := s.countMove(ctx, j.p, j.run, j.pr); asked || err != nil {
			return err
		}
	}
	if err := s.standGo(ctx, j, unmergedEarlyGo); err != nil {
		return err
	}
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
	return true, s.giveUpMerge(ctx, p, run, model.StopOther, fmt.Sprintf("%s#%s: the head moved in %d consecutive gate rounds; "+
		"nothing merged; retry the gate once the branch stops moving", MergeErrorDetail, strconv.Itoa(pr),
		p.Merge.MovedRounds))
}

// giveUpMerge asks the owner about a merge fanind gave up; the marked question frees the task's lane whatever its
// gate verdict (SCENARIOS CH-77).
func (s *Scheduler) giveUpMerge(ctx context.Context, p config.Project, run model.Run, cause model.StopCause,
	detail string) error {
	attrs := model.Attrs{model.AttrMergeGivenUp: model.AttrTrue}
	return s.askOwnerAttrs(ctx, p, run, cause, attrs, fixedDetail(detail))
}

// forgetMoves drops the counted moves, the remembered base sync and the base merges fanind made of task id.
func (s *MergeQueue) forgetMoves(id model.TaskID) {
	delete(s.movedRounds, id)
	delete(s.syncs, id)
	delete(s.made, id)
	delete(s.caughtUp, id)
}
