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

// redCause is the key of the failed checks of res, sorted, or "" when res names none.
func redCause(res gate.Result) string {
	failed := slices.Clone(res.Failed)
	slices.Sort(failed)
	return strings.Join(failed, ", ")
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
// gets no fix nudge but one diagnosis run on the upgrade model; a cause seen again goes to the owner. handled
// says redPR must not nudge (SCENARIOS GH-33).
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
	if !sameAsLastRed(evs, key, res.Head) {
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
	if err := s.openBreaker(ctx, p, run, BreakerPausedDetail+key); err != nil {
		return false, err
	}
	return true, s.askRepeatedRed(ctx, p, run, pr, fmt.Sprintf("%s#%d %s%s", GateErrorDetail, pr, BreakerAsk, key))
}

// sameAsLastRed reports whether the latest red CI verdict of evs failed exactly the checks of key on another head
// than head; the same head is the repeated red check of GH-32.
func sameAsLastRed(evs []model.Event, key, head string) bool {
	for _, ev := range slices.Backward(evs) {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.ParseGateVerdict(ev.Detail, ev.At)
		if err != nil || v.State != model.VerdictRed || len(v.Red) == 0 {
			continue
		}
		got := slices.Clone(v.Red)
		slices.Sort(got)
		return v.Head != head && strings.Join(got, ", ") == key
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
