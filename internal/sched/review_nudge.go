package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// The re-reads of a PR whose review was already nudged on its head (SCENARIOS GH-10).
const (
	// ReviewRepoll is how long the gate waits before it reads a PR again whose review was already nudged on its head.
	ReviewRepoll = 30 * time.Second
	// ReviewRepolls is how often the gate reads again before the task pauses for the owner.
	ReviewRepolls = 20
)

// reviewNudged is the head and review text of a run's last review nudge and the nudges skipped for it since.
type reviewNudged struct {
	key   string
	skips int
}

// reviewFails counts the failed review runs on one head of a task.
type reviewFails struct {
	head string
	n    int
}

// reviewKey names a review text on a PR head.
func reviewKey(head, text string) string {
	sum := sha256.Sum256([]byte(text))
	return head + ":" + hex.EncodeToString(sum[:])
}

// arbiterRules reports whether the arbiter of task id is ruling in this process.
func (s *GateControl) arbiterRules(id model.TaskID) bool {
	for _, a := range s.host.inflightLeases() {
		if l := a.lease; l.TaskID == id && l.Kind == model.LeaseReview && l.Subject == arbiterSubject {
			return true
		}
	}
	return false
}

// acceptedOrArbiter reports whether a red review needs no nudge: the owner accepted it, or the arbiter still rules on it.
func (s *GateControl) acceptedOrArbiter(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (bool, error) {
	if done, err := s.host.acceptedReview(ctx, p, run, pr, res); done || err != nil {
		return done, err
	}
	return s.awaitArbiter(ctx, p, run, pr)
}

// awaitArbiter holds the nudge while the arbiter of the task rules: it keeps the task gating and reads its PR again
// later, since the ruling decides whether the worker is sent back (SCENARIOS OC-50).
func (s *GateControl) awaitArbiter(ctx context.Context, p config.Project, run model.Run, pr int) (held bool, err error) {
	if !s.arbiterRules(run.TaskID) {
		return false, nil
	}
	s.host.gateStates()[run.TaskID] = gate.State{}
	_, err = storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(ReviewRepoll)})
	if err != nil {
		return true, fmt.Errorf("sched: read #%d of %s again: %w", pr, run.TaskID, err)
	}
	return true, nil
}

// repoll keeps the task gating and reads its PR again later: the review it nudged on this head is not nudged
// twice. After ReviewRepolls reads without news the task pauses with detail, unless head is set and the worktree
// still holds commits past it (SCENARIOS GH-117).
func (s *GateControl) repoll(ctx context.Context, p config.Project, run model.Run, pr int, head, detail string) error {
	n := s.nudgedReview[run.ID]
	n.skips++
	s.nudgedReview[run.ID] = n
	if n.skips > ReviewRepolls {
		return s.unpushedOrPause(ctx, p, run, pr, head, detail)
	}
	s.host.gateStates()[run.TaskID] = gate.State{}
	_, err := storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(ReviewRepoll)})
	if err != nil {
		return fmt.Errorf("sched: read #%d of %s again: %w", pr, run.TaskID, err)
	}
	return nil
}

// UnpushedHint is the hint of the nudge-no-push a spent review repoll sends: the PR, its head and the commits past it.
const UnpushedHint = "#%d is still at %s, the head the review read, and your worktree holds %d commits past it that " +
	"are not pushed. Finish the checks the project asks for before a push (`fanin_verify`), then push them"

// aheadHost is the host that reads a run's worktree against a pushed head; *Scheduler is one.
type aheadHost interface {
	aheadOf(ctx context.Context, p config.Project, run model.Run) (aheadRead, bool, error)
}

// unpushedOrPause reads run's worktree off the loop before the pause: a clean tree with commits past head gets one
// nudge-no-push per head instead; anything else, an unread tree included, pauses with detail (SCENARIOS GH-117).
func (s *GateControl) unpushedOrPause(ctx context.Context, p config.Project, run model.Run, pr int, head,
	detail string) error {
	pause := func(ctx context.Context) error { return s.host.pauseReview(ctx, p, run, model.StopOther, detail) }
	if head == "" {
		return pause(ctx)
	}
	if told, err := s.toldUnpushed(ctx, run, head); err != nil || told {
		if err != nil {
			return err
		}
		return pause(ctx)
	}
	h, ok := s.host.(aheadHost)
	if !ok {
		return pause(ctx)
	}
	read, ok, err := h.aheadOf(ctx, p, run)
	if err != nil {
		return err
	}
	if !ok {
		return pause(ctx)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		ahead, readErr := read(ctx, head)
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.host.gone(ctx, run.TaskID) {
				return
			}
			cur, err := s.d.Store.Run(ctx, run.ID)
			if err == nil && cur.State == run.State {
				err = s.aheadAnswered(ctx, p, cur, pr, head, ahead, readErr, pause)
			}
			if err != nil {
				s.host.fail(ctx, fmt.Errorf("sched: read the worktree of %s against %s: %w", run.TaskID, head, err))
			}
		})
	})
	return nil
}

// aheadAnswered nudges run to verify and push the commits ahead counts past head, or pauses.
func (s *GateControl) aheadAnswered(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	ahead TreeAhead, readErr error, pause func(context.Context) error) error {
	if readErr != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: worktree unread; the review pauses",
			"head", head, "err", readErr)
		return pause(ctx)
	}
	if !ahead.Clean || ahead.Commits == 0 {
		return pause(ctx)
	}
	hint := fmt.Sprintf(UnpushedHint, pr, head, ahead.Commits)
	return s.nudgeRed(ctx, p, run, prompt.NudgeNoPush, prompt.Vars{Hint: hint}, nil, nil, withHead(head))
}

// toldUnpushed reports whether run got nudge-no-push on head already.
func (s *GateControl) toldUnpushed(ctx context.Context, run model.Run, head string) (bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventWorkerNudged)
	if err != nil {
		return false, fmt.Errorf("sched: read the nudges of %s: %w", run.TaskID, err)
	}
	return slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.RunID == run.ID && ev.Detail == string(prompt.NudgeNoPush) && ev.Attrs[model.AttrHead] == head
	}), nil
}
