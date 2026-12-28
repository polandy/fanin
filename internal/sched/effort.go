package sched

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// The effort step of a red run (SCENARIOS AW-58).
const (
	// EffortCommand is the prompt that sets a Claude session's reasoning effort in place; the level follows.
	EffortCommand = "/effort "
	// EffortDetail is the detail prefix of the worker_nudged event of an effort step; the level follows.
	EffortDetail = "effort "
)

// nudgePlan is what a nudge adds to its prompt.
type nudgePlan struct {
	// effort is the level sent as an effort command before the nudge; empty sends none.
	effort string
	// goneHandover hands the run over with the nudge text when the worker's terminal no longer exists.
	goneHandover bool
	// head is the PR head the nudge is about, kept on its event; empty names none.
	head string
	// sent runs on the loop once the worker has the nudge; nil does nothing.
	sent func(ctx context.Context)
	// also writes in the transaction that records the nudge as sent; nil writes nothing.
	also func(ctx context.Context, tx *store.Tx) error
}

// newPlan applies opts to an empty plan.
func newPlan(opts []nudgeOpt) nudgePlan {
	var o nudgePlan
	for _, f := range opts {
		f(&o)
	}
	return o
}

// delivered runs the plan's sent hook, if it has one.
func (o nudgePlan) delivered(ctx context.Context) {
	if o.sent != nil {
		o.sent(ctx)
	}
}

// handedOver runs the sent hook after a cold handover that returned no err, and returns err.
func (o nudgePlan) handedOver(ctx context.Context, err error) error {
	if err == nil {
		o.delivered(ctx)
	}
	return err
}

// record writes also and appends the worker_nudged event of the effort step, if the plan has them.
func (o nudgePlan) record(ctx context.Context, tx *store.Tx, p config.Project, run model.Run) error {
	if o.also != nil {
		if err := o.also(ctx, tx); err != nil {
			return err
		}
	}
	if o.effort == "" {
		return nil
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID, Detail: EffortDetail + o.effort,
		Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindEffort), model.AttrEffort: o.effort}})
	return err
}

// send submits the effort command, if any, and then text to the worker.
func (o nudgePlan) send(ctx context.Context, rt runtime.WorkerRuntime, log *slog.Logger, h runtime.RunHandle,
	text string) error {
	if o.effort != "" {
		if err := promptSubmitted(ctx, rt, log, h, EffortCommand+o.effort); err != nil {
			return err
		}
	}
	return promptSubmitted(ctx, rt, log, h, text)
}

// nudgeOpt changes a nudge.
type nudgeOpt func(*nudgePlan)

// withGoneHandover continues a task whose terminal is gone in a fresh run that starts with the nudge text.
func withGoneHandover() nudgeOpt { return func(o *nudgePlan) { o.goneHandover = true } }

// withHead records the PR head the nudge is about.
func withHead(sha string) nudgeOpt { return func(o *nudgePlan) { o.head = sha } }

// withSent runs fn on the loop once the nudge was sent.
func withSent(fn func(ctx context.Context)) nudgeOpt { return func(o *nudgePlan) { o.sent = fn } }

// withRecord writes fn in the transaction that records the nudge as sent, never while it is held.
func withRecord(fn func(ctx context.Context, tx *store.Tx) error) nudgeOpt {
	return func(o *nudgePlan) { o.also = fn }
}

// withEffort sends the effort command for level before the nudge and records the step.
func withEffort(level string) nudgeOpt { return func(o *nudgePlan) { o.effort = level } }

// spentOrRaised is spent, and also a spent run whose fix round stayed red after its effort step.
func spentOrRaised(b model.Budget, lim config.Budgets) (string, model.RolloverReason) {
	if reason, why := spent(b, lim); reason != "" || b.Effort == "" {
		return reason, why
	}
	return fmt.Sprintf("fix round %d still red after effort was raised to %s", b.FixRounds, b.Effort),
		model.RolloverFixBudget
}

// effortOpts is the nudge option of the effort step a red run takes now, none when it takes none.
func (s *Scheduler) effortOpts(ctx context.Context, p config.Project, run model.Run) ([]nudgeOpt, error) {
	step, err := s.effortStep(ctx, p, run)
	if err != nil || step == "" {
		return nil, err
	}
	return []nudgeOpt{withEffort(step)}, nil
}

// effortStep is the level a run's first red raises it to: the second rung of its kind's ladder. It is empty when
// the run took the step already, or its kind has no ladder of two levels or runs in the opencode sandbox.
func (s *Scheduler) effortStep(ctx context.Context, p config.Project, run model.Run) (string, error) {
	if run.Budget.Effort != "" {
		return "", nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return "", fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	ladder := s.d.Config.WorkerKinds[kind].EffortLadder
	if kind == intake.KindOpencode || len(ladder) < 2 {
		return "", nil
	}
	return ladder[1], nil
}

// nudgePhase names the token phase a nudge opens: a fix round when it counted one, else the nudge itself.
func nudgePhase(name prompt.Name, roundsBefore, roundsAfter int, effort string) (model.Phase, string) {
	if roundsAfter > roundsBefore {
		label := fmt.Sprintf("fix-%d", roundsAfter)
		if effort != "" {
			label += "/" + effort
		}
		return model.PhaseFix, label
	}
	return model.PhaseNudge, string(name)
}
