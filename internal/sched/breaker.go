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

// The words of the red-cause breaker (SCENARIOS GH-33).
const (
	// BreakerDiagnosisDetail leads the breaker_opened detail of the one diagnosis run a repeated cause gets.
	BreakerDiagnosisDetail = "diagnosis: "
	// BreakerPausedDetail leads the breaker_opened detail of the pause a cause that survived the diagnosis gets.
	BreakerPausedDetail = "paused: "
	// BreakerAsk is the owner detail of a red cause that the fix round and the diagnosis run did not clear.
	BreakerAsk = "the same red cause after a fix round and a diagnosis run: "
)

// redCause is the key of the failed checks of res, sorted, or "" when res names none; it carries the failing step
// and first error of each check when the gate stored them.
func redCause(res gate.Result) string {
	if res.RedKey != "" {
		return res.RedKey
	}
	return checksKey(res.Failed)
}

// checksKey is failed sorted and joined, the key of a cause without CI log data.
func checksKey(failed []string) string {
	failed = slices.Clone(failed)
	slices.Sort(failed)
	return strings.Join(failed, ", ")
}

// redKey is the red-cause key of the failed checks of res with the failing step and first error of each, read from
// the failed CI log of PR pr; a check the log does not name, or an unreadable log, keeps the plain check name. A key
// res already carries, as a sticky red does (GH-83), is kept.
func (s *Scheduler) redKey(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) string {
	if res.RedKey != "" || res.Cause != gate.CauseCI || len(res.Failed) == 0 || s.d.FailLog == nil {
		return res.RedKey
	}
	d := s.ciDigest(ctx, p, run, pr)
	if d.Unreadable != "" {
		return ""
	}
	parts := make([]string, 0, len(res.Failed))
	for _, check := range res.Failed {
		var steps []string
		for _, j := range d.Jobs {
			if j.Name != check || j.Step == "" {
				continue
			}
			step := " / " + j.Step
			if j.FirstError != "" {
				step += ": " + j.FirstError
			}
			steps = append(steps, step)
		}
		slices.Sort(steps)
		parts = append(parts, check+strings.Join(steps, ""))
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

// breakOrDiagnose runs the red-cause breaker, then the diagnosis run after DiagnosisAfterFixRounds fix rounds;
// handled says redPR must not nudge.
func (s *Scheduler) breakOrDiagnose(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) (handled bool, err error) {
	if handled, err := s.breaker(ctx, p, run, pr, res, why); handled || err != nil {
		return handled, err
	}
	if run.Budget.FixRounds < DiagnosisAfterFixRounds {
		return false, nil
	}
	return s.diagnose(ctx, p, run, why)
}

// breaker compares the red cause of the CI verdict res with the task's previous red CI verdict. A cause seen twice
// gets no fix nudge but one diagnosis run on the upgrade model; a cause seen again waits for the open fix tasks of its
// failing tests, else goes to the owner. handled says redPR must not nudge (SCENARIOS GH-33, GH-101).
func (s *Scheduler) breaker(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) (handled bool, err error) {
	key := redCause(res)
	if res.Cause != gate.CauseCI || key == "" {
		return false, nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	if !sameAsLastRed(triagedRed(evs, run.ID, res.Head), key, res.Head) {
		return false, nil
	}
	opened := slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Type == model.EventBreakerOpened && strings.HasSuffix(ev.Detail, key)
	})
	if !opened {
		cur, err := s.d.Store.Run(ctx, run.ID)
		if err != nil {
			return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
		}
		started, err := s.diagnose(ctx, p, cur, fmt.Sprintf("the red cause %s came back: %s", key, why))
		if err != nil {
			return false, err
		}
		if started {
			return true, s.openBreaker(ctx, p, run, BreakerDiagnosisDetail+key)
		}
	}
	if parked, err := s.parkRedOnFix(ctx, p, run, pr, res.Failed); parked || err != nil {
		return parked, err
	}
	if err := s.openBreaker(ctx, p, run, BreakerPausedDetail+key); err != nil {
		return false, err
	}
	return true, s.askRepeatedRed(ctx, p, run, pr, fmt.Sprintf("%s#%d %s%s", GateErrorDetail, pr, BreakerAsk, key),
		true)
}

// sameAsLastRed reports whether the latest red CI verdict of evs failed exactly the checks of key on another head
// than head; the same head is the repeated red check of GH-32.
func sameAsLastRed(evs []model.Event, key, head string) bool {
	for _, ev := range slices.Backward(evs) {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(ev)
		if err != nil || v.State != model.VerdictRed || len(v.Red) == 0 {
			continue
		}
		got := v.Cause
		if got == "" {
			got = checksKey(v.Red)
		}
		return v.Head != head && got == key
	}
	return false
}

// openBreaker records detail as a breaker_opened event of run's task.
func (s *Scheduler) openBreaker(ctx context.Context, p config.Project, run model.Run, detail string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventBreakerOpened, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
			Detail: detail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the breaker of %s: %w", run.TaskID, err)
	}
	return nil
}
