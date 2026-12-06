package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// SuspectRepeats is how many namings of one suspect test since its last fix task queue a new one (BR-2).
	SuspectRepeats = 2
	// VerifyRedNudges is how many verify_red_outside_diff reports of one task get a nudge; the next pauses it (BR-5).
	VerifyRedNudges = 1
	// SuspectFixTitle leads the title of the fix task a suspect test queues.
	SuspectFixTitle = "fix(test): red outside the diff: "
	// verifyRedDetail names the cause of a task paused on a suspect test.
	verifyRedDetail = "verify red outside the diff: "
	// FixMergedDetail is the task_resumed detail of a task paused on a suspect test whose fix task merged.
	FixMergedDetail = "resumed: fix task %s merged, %s was red outside the diff"
)

// blocked applies the policy of the result's reason class; refused widen paths go to widenOrAsk, a red scope to
// scopeBlocked, else no reason asks the owner (SCENARIOS BR-2 to BR-5, SC-8, SC-9).
func (s *Scheduler) blocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	switch res.Reason {
	case model.ReasonEnvBroken:
		return s.toOwner(ctx, p, run, model.TaskPaused,
			PausedDetail+run.Worker.Agent+": "+string(res.Reason)+": "+res.Text)
	case model.ReasonVerifyRedOutsideDiff:
		return s.verifyRed(ctx, p, task, run, res)
	default:
		outside := scope.Outside(task.AllowedPaths, res.WidenPaths)
		if len(task.AllowedPaths) > 0 && len(outside) > 0 {
			return s.widenOrAsk(ctx, p, run, outside, fmt.Sprintf(widenWhyPush, run.ID), entryBlocked)
		}
		if took, err := s.scopeBlocked(ctx, p, task, run, res); took || err != nil {
			return err
		}
		return s.blockAnalysis(ctx, p, run, res.Text)
	}
}

// verifyRed records the suspect test and nudges a PR worker on, else pauses the task (SCENARIOS BR-2, BR-5).
func (s *Scheduler) verifyRed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	key := model.SuspectKey(res.Test)
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeVerifyRed)
	if err != nil {
		return err
	}
	nudge := task.Shape == model.ShapePR && n < VerifyRedNudges
	var fix model.TaskID
	now := s.d.Clock.Now()
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if fix, err = queueSuspectFix(ctx, tx, p, run, key, "", ""); err != nil {
			return err
		}
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
			RunID: run.ID, FixTask: fix}); err != nil {
			return err
		}
		if !nudge {
			return nil
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeVerifyRed)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, now, TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: record suspect test %s of %s: %w", key, run.TaskID, err)
	}
	if !nudge {
		detail := PausedDetail + run.Worker.Agent + ": " + verifyRedDetail + key + ": " + res.Text
		_, err := s.toOwnerWith(ctx, p, run, model.TaskPaused, false, func(ctx context.Context, tx *store.Tx) (string, error) {
			return detail, tx.AddSuspectWait(ctx, p.Name, key, run.TaskID)
		})
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeVerifyRed, prompt.Vars{Hint: key}, nil, nil)
}

// queueSuspectFix creates key's fix task, with digestText of the failed log when one is at hand, on the SuspectRepeats-th naming without a live one; it returns its ID or empty. An open lane task that fixes the same test or file is returned instead of a second task (SCENARIOS CH-39); causeKey is the digest cause key or "".
func queueSuspectFix(ctx context.Context, tx *store.Tx, p config.Project, run model.Run,
	key, digestText, causeKey string) (model.TaskID, error) {
	rows, err := tx.SuspectTests(ctx, p.Name, key)
	if err != nil {
		return "", err
	}
	since := rows
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].FixTask == "" {
			continue
		}
		last, err := tx.Task(ctx, rows[i].FixTask)
		if err != nil {
			return "", err
		}
		if !last.State.Terminal() {
			return "", nil
		}
		since = rows[i+1:]
		break
	}
	if len(since)+1 < SuspectRepeats {
		return "", nil
	}
	var tasks []string
	for _, r := range since {
		if !slices.Contains(tasks, string(r.TaskID)) {
			tasks = append(tasks, string(r.TaskID))
		}
	}
	if !slices.Contains(tasks, string(run.TaskID)) {
		tasks = append(tasks, string(run.TaskID))
	}
	cause := model.CauseOfText("", key).WithTests(key)
	cause.Key = causeKey
	if m, dup, err := tx.LaneMatch(ctx, p.Name, "", cause); err != nil || dup {
		return m.Task, err
	}
	id, err := tx.NextTaskID(ctx, p.Name)
	if err != nil {
		return "", err
	}
	title := SuspectFixTitle + key
	text := title + "\n\nTasks " + strings.Join(tasks, ", ") + " found " + key + " red for a cause outside " +
		"their diff. Find the root cause and fix it; do not skip, retry or loosen the test. " + digest.SuspectTimeoutHint
	if digestText != "" {
		text += "\n\nCI log digest:\n" + digestText
	}
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title,
		Prompt: text, Priority: model.PriorityHigh, FixLane: true, OwnerTask: true}); err != nil {
		return "", err
	}
	if err := tx.SetFixCause(ctx, id, cause); err != nil {
		return "", err
	}
	return id, nil
}
