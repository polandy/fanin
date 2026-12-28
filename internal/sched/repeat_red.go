package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The words of a repeated red check (SCENARIOS GH-32).
const (
	// RepeatRedDetail leads the detail of a task parked because a fresh run reported a head whose red check an
	// earlier run reported too.
	RepeatRedDetail = "paused: the same red check on the same head again: "
	// RepeatRedAsk is the owner detail of a repeated red check that a fix round did not clear.
	RepeatRedAsk = "the same red check on the same head after a fix round: "
)

// repeatRed decides a red CI verdict res of PR pr whose head and failed checks an earlier run of the task already
// got red: a check red on the base too parks the task behind a ci hold and its one fix task; any other check gets
// one more fix round, then goes to the owner. repeated says the verdict is a repeat, parked that the task is
// parked and redPR must not run (SCENARIOS GH-32).
func (s *Scheduler) repeatRed(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (repeated, parked bool, err error) {
	if res.Cause != gate.CauseCI || res.Head == "" || len(res.Failed) == 0 {
		return false, false, nil
	}
	seen, again, err := s.redHistory(ctx, run, res)
	if err != nil || !seen {
		return false, false, err
	}
	key := strings.Join(res.Failed, ", ")
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if again {
		return true, true, s.askRepeatedRed(ctx, p, run, pr, fmt.Sprintf("%s#%d %s%s", GateErrorDetail, pr, RepeatRedAsk,
			key), false)
	}
	if s.d.BaseCI == nil {
		return true, true, s.askOwner(ctx, p, run, model.StopOther, fmt.Sprintf("%s#%d: cannot compare %s with %s: no base CI",
			GateErrorDetail, pr, key, p.Base))
	}
	base := s.logs.baseOf(run.TaskID)
	if base == nil {
		return false, false, fmt.Errorf("%w: base of the repeated red of %s; the gate reads again", ErrLogNotRead, run.TaskID)
	}
	if base.headErr != nil {
		return true, true, s.askOwner(ctx, p, run, model.StopGate, fmt.Sprintf("%s#%d: CI of %s unreadable, cannot place %s: %v",
			GateErrorDetail, pr, p.Base, key, base.headErr))
	}
	if verdict, red := baseVerdict(base.head.Checks); verdict != ciRed || !containsAll(red, res.Failed) {
		log.InfoContext(ctx, "sched: repeated red check is the diff's own, one more fix round", "checks", key,
			"head", res.Head)
		return true, false, nil
	}
	fix, err := s.adoptableFix(ctx, p, base.head, res.Failed)
	if err != nil {
		return true, true, s.askOwner(ctx, p, run, model.StopOther, fmt.Sprintf("%s#%d: cannot look for an existing fix of %s: %v",
			GateErrorDetail, pr, key, err))
	}
	if hold, held, err := s.activeCIHold(ctx, p.Name, ""); err != nil {
		return true, true, err
	} else if held {
		fix = hold.FixTask
	} else if fix == "" && base.logErr != nil {
		return true, true, s.askOwner(ctx, p, run, model.StopGate, fmt.Sprintf("%s#%d: set the ci hold of %s: %v",
			GateErrorDetail, pr, p.Name, base.logErr))
	} else if fix, err = s.setCIHold(ctx, p, res.Failed, base.head, fix, base.digest); err != nil {
		return true, true, err
	}
	log.InfoContext(ctx, "sched: repeated red check outside the diff, ci hold", "checks", key, "head", res.Head,
		"fix_task", fix)
	err = s.parkOnFix(ctx, p, run, key, fix, RepeatRedDetail+key)
	return true, true, err
}

// redHistory reads the earlier red verdicts of the task: seen when a run other than run got res.Head red on the
// failed checks, again when such a repeat was already decided on that head.
func (s *Scheduler) redHistory(ctx context.Context, run model.Run, res gate.Result) (seen, again bool, err error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	failed := slices.Clone(res.Failed)
	slices.Sort(failed)
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(ev)
		if err != nil || v.State != model.VerdictRed || v.Head != res.Head {
			continue
		}
		got := slices.Clone(v.Red)
		slices.Sort(got)
		if !slices.Equal(got, failed) {
			continue
		}
		if v.Repeat {
			again = true
		}
		if ev.RunID != run.ID {
			seen = true
		}
	}
	return seen, again, nil
}

// parkOnFix pauses the task until fix merges: it waits on the suspect key of the fix task like a suspect test.
func (s *Scheduler) parkOnFix(ctx context.Context, p config.Project, run model.Run, key string, fix model.TaskID,
	detail string) error {
	_, err := s.toOwnerWith(ctx, p, run, model.TaskPaused, model.StopOther, nil, func(ctx context.Context, tx *store.Tx) (string, error) {
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
			RunID: run.ID, FixTask: fix}); err != nil {
			return "", err
		}
		return detail, tx.AddSuspectWait(ctx, p.Name, key, run.TaskID)
	})
	return err
}

// containsAll reports whether have holds every name of want.
func containsAll(have, want []string) bool {
	return !slices.ContainsFunc(want, func(n string) bool { return !slices.Contains(have, n) })
}

// earlierReds lists the red CI verdicts recorded for task id, so the gate can tell a check run the fix round has
// not replaced from a new one (SCENARIOS GH-91).
func (s *Scheduler) earlierReds(ctx context.Context, id model.TaskID) ([]gate.EarlierRed, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	var out []gate.EarlierRed
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		if v, err := model.GateVerdictOf(ev); err == nil && v.State == model.VerdictRed &&
			v.Reason == model.ReasonCIRed && v.Head != "" && !v.At.IsZero() {
			out = append(out, gate.EarlierRed{Head: v.Head, At: v.At})
		}
	}
	return out, nil
}

// gateTarget is the gate reader and target of PR pr of task id, with the task's earlier reds and stopped CI set.
func (s *Scheduler) gateTarget(ctx context.Context, p config.Project, id model.TaskID, pr int) (gate.Reader, gate.Target,
	error) {
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return nil, target, err
	}
	if target.EarlierReds, err = s.earlierReds(ctx, id); err != nil {
		return nil, target, err
	}
	target.Stopped, err = s.d.stoppedCI(ctx, id)
	return r, target, err
}
