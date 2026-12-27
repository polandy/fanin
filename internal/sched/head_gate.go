package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// HeadUnreadableLog is logged at error level when a head trigger cannot read the PR head; nothing starts (GH-42).
const HeadUnreadableLog = "sched: PR head unreadable, no gate started"

// HeadDetail is the run detail of a run whose PR head moved without a report (SCENARIOS GH-39).
const HeadDetail = "PR head moved"

// headState is what the loop keeps of PR heads: gated is the head of each task's last gate start, moving a head
// move whose gate is on its way, polls a head read in flight, again a push that came during one, owed a run a
// head move reported whose gate has not started. sentBack is a head whose worker went back to work before its gate,
// steps the steps on the way to the gate in flight, newer the last head seen during them, begun the head read for a run
// that is starting.
type headState struct {
	gated, moving, sentBack, newer map[model.TaskID]string
	// text is the fingerprint of the PR title and body the last gate step read (SCENARIOS GH-111).
	text               map[model.TaskID]string
	polls, again, owed map[model.TaskID]bool
	steps              map[model.TaskID]int
	begun              map[model.RunID]string
	// forge is the hold on forge calls after a rate limit, by forge account name (GH-95).
	forge map[string]rateHold
}

func newHeadState() headState {
	return headState{gated: map[model.TaskID]string{}, text: map[model.TaskID]string{}, moving: map[model.TaskID]string{}, polls: map[model.TaskID]bool{},
		again: map[model.TaskID]bool{}, owed: map[model.TaskID]bool{}, sentBack: map[model.TaskID]string{},
		newer: map[model.TaskID]string{}, steps: map[model.TaskID]int{}, begun: map[model.RunID]string{}}
}

// forget drops the gated head and PR text of an ended task.
func (h headState) forget(id model.TaskID) {
	delete(h.gated, id)
	delete(h.text, id)
}

// headAt is the detail of a gate_started event: the PR and the head the turn starts on.
func headAt(pr int, sha string) string {
	if sha == "" {
		return "#" + strconv.Itoa(pr)
	}
	return "#" + strconv.Itoa(pr) + " at " + sha
}

// HeadSeen hands a push of branch in project to the loop, which reads the PR head of each open PR task on that
// branch (SCENARIOS GH-40); it fails only when ctx ends before the loop took it.
func (s *Scheduler) HeadSeen(ctx context.Context, project, branch string) error {
	if !s.post(ctx, func(ctx context.Context) { s.pushed(ctx, project, branch) }) {
		return fmt.Errorf("sched: push of %s in %s not taken: %w", branch, project, context.Cause(ctx))
	}
	return nil
}

// pushed reads the head of every open PR task of project whose run or task branch is branch.
func (s *Scheduler) pushed(ctx context.Context, project, branch string) {
	p, ok := s.project(project)
	if !ok || branch == "" {
		return
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: push of %s: read the tasks of %s: %w", branch, p.Name, err))
		return
	}
	for _, t := range tasks {
		if t.State != model.TaskRunning && t.State != model.TaskGating {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			s.fail(ctx, fmt.Errorf("sched: push of %s: read the runs of %s: %w", branch, t.ID, err))
			return
		}
		run, pr, ok := headTarget(t, runs, s.heads.owed[t.ID])
		if ok && (run.Branch == branch || t.Branch == branch) {
			s.readHead(ctx, p, t.ID, run, pr)
		}
	}
}

// pollHeads reads the head of every PR task the reconcile pass found running with a known PR or gating (GH-39).
func (s *Scheduler) pollHeads(ctx context.Context, pr progress) {
	for _, t := range pr.tasks {
		p, ok := s.project(t.Project)
		if !ok {
			continue
		}
		if run, n, ok := headTarget(t, pr.runs[t.ID], s.heads.owed[t.ID]); ok {
			s.readHead(ctx, p, t.ID, run, n)
		}
	}
}

// headTarget is the run and PR whose head task t follows: a gating task, or a running one whose PR is known and
// whose latest run works or was reported by a head move; owed says a head move reported it and its gate has not started.
func headTarget(t model.Task, runs []model.Run, owed bool) (model.Run, int, bool) {
	if t.Shape != model.ShapePR || (t.State != model.TaskRunning && t.State != model.TaskGating) {
		return model.Run{}, 0, false
	}
	run, pr, ok := gatedPR(t, runs)
	if !ok || t.State == model.TaskGating {
		return run, pr, ok
	}
	switch run.State {
	case model.RunWorking, model.RunStalled:
		return run, pr, true
	case model.RunReported:
		return run, pr, run.Result == nil || owed
	}
	return model.Run{}, 0, false
}

// readHead reads the PR head in the background and hands it to headSeen; an unreadable head is logged and starts
// nothing (SCENARIOS GH-42). A push during a read in flight is read again once it ends; a task with a gate turn in
// flight is read by the next pass.
func (s *Scheduler) readHead(ctx context.Context, p config.Project, id model.TaskID, run model.Run, pr int) {
	if s.d.Gates == nil || s.busy[id] != turnIdle {
		return
	}
	if s.heads.polls[id] {
		s.heads.again[id] = true
		return
	}
	log := s.logFor(p.Name, id, run.ID)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		log.ErrorContext(ctx, HeadUnreadableLog, "pr", pr, "err", err)
		return
	}
	s.heads.polls[id] = true
	s.goCounted(ctx, log, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.post(ctx, func(ctx context.Context) {
			delete(s.heads.polls, id)
			again := s.heads.again[id]
			delete(s.heads.again, id)
			if ctx.Err() != nil {
				return
			}
			if again {
				defer s.readHead(ctx, p, id, run, pr)
			}
			if err != nil {
				log.ErrorContext(ctx, HeadUnreadableLog, "pr", pr, "err", err)
				return
			}
			if err := s.headSeen(ctx, p, id, pr, head); err != nil {
				s.fail(ctx, fmt.Errorf("sched: gate the new head of #%d of %s: %w", pr, id, err))
			}
		})
	})
}

// headSeen starts a gate turn on head when it is not the task's gated head (SCENARIOS GH-39, GH-40, GH-104), else it
// looks only for a conflict of a PR that waits for the go (CF-7). A running task goes the done_pr way, a gating one gates
// again once no gate turn or merge is in flight. A working run is told once of a head it did not push (GH-105).
func (s *Scheduler) headSeen(ctx context.Context, p config.Project, id model.TaskID, pr int, head forge.PR) error {
	return s.headJudged(ctx, p, id, pr, head, nil)
}

// headJudged is headSeen with what is known of head on a carried gate; nil is a head nobody judged (SCENARIOS MG-56).
func (s *Scheduler) headJudged(ctx context.Context, p config.Project, id model.TaskID, pr int, head forge.PR,
	judged *judgedHead) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	run, n, ok := headTarget(task, runs, s.heads.owed[id])
	sha := head.HeadSHA
	if !ok || n != pr || sha == "" {
		return nil
	}
	if sha == s.heads.gated[id] {
		return s.readyConflict(ctx, p, run, pr, head)
	}
	if s.heads.gated[id] == "" {
		// A task gated before gated_head was kept adopts the head without a turn.
		s.heads.gated[id] = sha
		return s.transition(ctx, nil)
	}
	if task.State == model.TaskGating {
		if taken, err := s.gatingHead(ctx, p, run, pr, head, judged); taken || err != nil {
			return err
		}
	}
	if driven, err := s.headDriven(ctx, id, sha); err != nil || driven {
		return err
	}
	return s.headTurn(ctx, p, run, pr, head)
}

// headTurn sends head of running run's PR through hygiene and scope to its gate; a run that pushed it is reported.
func (s *Scheduler) headTurn(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	id, sha := run.TaskID, head.HeadSHA
	carried, err := s.carriedHead(ctx, run, sha)
	if err != nil {
		return err
	}
	s.heads.moving[id] = sha
	if carried {
		err = s.tellCarried(ctx, p, run, pr, sha)
	} else if run, err = s.headReport(ctx, p, run); err == nil {
		s.heads.owed[id] = true
	}
	if err == nil {
		err = s.headRead(ctx, p, run, pr, head)
	}
	if err != nil {
		// A failed start is no start: the next read of this head gates it, also when the run is reported by now.
		delete(s.heads.moving, id)
		s.heads.owed[id] = run.State == model.RunReported
	}
	return err
}

// headReport moves the working run whose PR head moved to reported, as a done_pr report would, and disarms its
// stall and timeout timers.
func (s *Scheduler) headReport(ctx context.Context, p config.Project, run model.Run) (model.Run, error) {
	if run.State == model.RunReported {
		return run, nil
	}
	timers, err := s.kindTimers(ctx, run.TaskID, runTimers)
	if err != nil {
		return run, err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := toReported(ctx, tx, run, HeadDetail); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return run, fmt.Errorf("sched: report the head move of run %s in %s: %w", run.ID, p.Name, err)
	}
	run.State = model.RunReported
	return run, nil
}

// regateHead starts a fresh gate turn of a gating task on its new head; the old head's gate wait ends. attrs are those
// of its gate_started event.
func (s *Scheduler) regateHead(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR,
	attrs model.Attrs) error {
	waits, err := s.gateWaits(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if err := s.endReviews(ctx, p, run.TaskID, head.HeadSHA); err != nil {
		return err
	}
	prev := s.heads.gated[run.TaskID]
	s.heads.gated[run.TaskID] = head.HeadSHA
	err = s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, waits); err != nil {
			return err
		}
		if err := tx.SetTaskPR(ctx, run.TaskID, pr); err != nil {
			return err
		}
		return gateStarted(ctx, tx, p, run, pr, head.HeadSHA, attrs)
	})
	if err != nil {
		s.heads.gated[run.TaskID] = prev
		return fmt.Errorf("sched: gate the new head of task %s: %w", run.TaskID, err)
	}
	delete(s.gates, run.TaskID)
	return s.gateRead(ctx, p, run, pr, &head)
}

// startGate moves the task to gating and reads the gate of its PR, first from head when it is set (SCENARIOS GH-11);
// gate_started and the gated head are written with the move (GH-39). A second way to the same head starts nothing, nor
// does a head that a newer one outran (GH-104).
func (s *Scheduler) startGate(ctx context.Context, p config.Project, run model.Run, pr int, head *forge.PR) error {
	id := run.TaskID
	var sha string
	if head != nil {
		sha = head.HeadSHA
	}
	if sha != "" && sha == s.heads.gated[id] {
		task, err := s.d.Store.Task(ctx, id)
		if err != nil || task.State == model.TaskGating {
			return err
		}
	}
	if s.outrun(id, sha) {
		return nil
	}
	if sha != "" {
		if err := s.endReviews(ctx, p, id, sha); err != nil {
			return err
		}
	}
	prev := s.heads.gated[id]
	if sha != "" {
		s.heads.gated[id] = sha
	}
	s.heads.endTurn(id)
	delete(s.expected, id)
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskGating, GatingDetail+"#"+strconv.Itoa(pr)); err != nil {
			return err
		}
		if err := tx.SetTaskPR(ctx, id, pr); err != nil {
			return err
		}
		return gateStarted(ctx, tx, p, run, pr, sha, nil)
	})
	if err != nil {
		s.heads.gated[id] = prev
		return fmt.Errorf("sched: gate task %s: %w", id, err)
	}
	delete(s.gates, run.TaskID)
	return s.gateRead(ctx, p, run, pr, head)
}

// reportTimers is the timers a result disarms: all of the task's, but the gate timers of a task a head move already
// put to gating (SCENARIOS GH-41).
func (s *Scheduler) reportTimers(ctx context.Context, id model.TaskID) ([]store.Timer, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read task %s: %w", id, err)
	}
	timers, err := s.taskTimers(ctx, id)
	if err != nil || task.State != model.TaskGating {
		return timers, err
	}
	return slices.DeleteFunc(timers, func(t store.Timer) bool { return gateTimer(t.Kind) }), nil
}

// kindTimers is the armed timers of task whose kind is one of kinds.
func (s *Scheduler) kindTimers(ctx context.Context, task model.TaskID, kinds []string) ([]store.Timer, error) {
	timers, err := s.taskTimers(ctx, task)
	if err != nil {
		return nil, err
	}
	var out []store.Timer
	for _, t := range timers {
		if slices.Contains(kinds, t.Kind) {
			out = append(out, t)
		}
	}
	return out, nil
}

// readAgain serves a gate read asked for while run's was in flight: the newest run's when a fresh run superseded run,
// else run's own unless its step was final.
func (s *Scheduler) readAgain(ctx context.Context, p config.Project, run model.Run, pr int, final bool) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if next, npr, ok := gatedPR(task, runs); ok && next.ID != run.ID {
		return s.gateAgain(ctx, p, next, npr)
	}
	if final {
		return nil
	}
	return s.gateTurn(ctx, p, run, pr)
}

// gateOutran drops a gate answer older than the review of head and reads the gate again (SCENARIOS OC-15).
func (s *Scheduler) gateOutran(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if skip, err := s.staleGate(ctx, run); err != nil || skip {
		return err
	}
	delete(s.gates, run.TaskID)
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, ReviewOutran, "pr", pr, "head", head)
	return s.gateAgain(ctx, p, run, pr)
}

// gateAgain reads the gate of pr again while the task still gates and its own merge is not in flight.
func (s *Scheduler) gateAgain(ctx context.Context, p config.Project, run model.Run, pr int) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State != model.TaskGating || s.inFlight(run.TaskID, model.LeaseMerge) {
		return nil
	}
	return s.gateTurn(ctx, p, run, pr)
}
