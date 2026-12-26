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
	// SuspectFixExistsDetail is the suspect_test detail of a naming that an open task naming the test already covers.
	SuspectFixExistsDetail = "no fix task queued: open task %s already names %s"
	// SuspectFixTitle leads the title of the fix task a suspect test queues.
	SuspectFixTitle = "fix(test): red outside the diff: "
	// SuspectFixGuide follows the evidence in the prompt of a suspect test's fix task (SCENARIOS QL-40).
	SuspectFixGuide = "Find the root cause and fix it. " + prompt.TimingRule + " " + digest.SuspectTimeoutHint
	// RestartResumeDetail leads the task_resumed detail of a task whose env_broken block fell in a daemon restart (BR-7).
	RestartResumeDetail = "resumed: env_broken during a daemon restart: "
	// RestartResumes is how many env_broken blocks of one task a daemon restart explains; the next pauses it (BR-7).
	RestartResumes = 1
	// RepeatedEnvDetail leads the paused detail of a task whose run reported the same env_broken cause as an earlier run:
	// resuming it again would meet the same environment (BR-14).
	RepeatedEnvDetail = "env_broken again on the same cause, a plain resume repeats it; fix the worker environment " +
		"first (remove a broken dependency link, run the project's install command), then resume: "
	// restartScanPage is how many events one read of the restart scan takes.
	restartScanPage = 1000
	// PredecessorMarker in a blocked text says the task found its predecessor missing from main (BR-8).
	PredecessorMarker = "predecessor not on main"
	// ParkedDetail leads the task_resumed detail of a task parked after its still open predecessor.
	ParkedDetail = "parked after "
	// verifyRedDetail names the cause of a task paused on a suspect test.
	verifyRedDetail = "verify red outside the diff: "
	// faninFileDetail names the cause of a task paused on a red path git does not track.
	faninFileDetail = "red path is untracked, fanin's own file, not a project test: "
	// FixMergedDetail is the task_resumed detail of a task paused on a suspect test whose fix task merged.
	FixMergedDetail = "resumed: fix task %s merged, %s was red outside the diff"
)

// blocked applies the policy of the result's reason class; refused widen paths go to widenOrAsk, a red scope to
// scopeBlocked, else no reason asks the owner; an own red is taken first (BR-2 to BR-5, BR-18, SC-8, SC-9).
func (s *Scheduler) blocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	if res.Reason == model.ReasonVerifyRedOutsideDiff || res.Reason == model.ReasonNeedsDecision {
		if parked, err := s.parkOnReserve(ctx, p, task, run); parked || err != nil {
			return err
		}
	}
	switch res.Reason {
	case model.ReasonEnvBroken:
		if resumed, err := s.restartResume(ctx, p, task, run, res); resumed || err != nil {
			return err
		}
		again, err := s.envBrokenBefore(ctx, task.ID, res.Text)
		if err != nil {
			return err
		}
		lead := string(res.Reason) + ": "
		if again {
			lead = RepeatedEnvDetail
		}
		_, err = s.toOwnerWith(ctx, p, run, model.TaskPaused, model.StopEnv, model.Attrs{model.AttrCause: normalizeCause(res.Text)},
			fixedDetail(PausedDetail+run.Worker.Agent+": "+lead+res.Text))
		return err
	case model.ReasonVerifyRedOutsideDiff:
		return s.verifyRed(ctx, p, task, run, res)
	default:
		if parked, err := s.parkOnPredecessor(ctx, p, task, run, res); parked || err != nil {
			return err
		}
		if held, err := s.scopeQuestionOpen(ctx, run); held || err != nil {
			return err
		}
		outside := scope.Outside(task.AllowedPaths, res.WidenPaths)
		if len(task.AllowedPaths) > 0 && len(outside) > 0 {
			return s.widenOrAsk(ctx, p, run, outside, "", fmt.Sprintf(widenWhyPush, run.ID), entryBlocked)
		}
		if len(res.WidenPaths) > 0 && len(task.AllowedPaths) > 0 {
			return s.nudgeOn(ctx, p, run, prompt.NudgeScopeWidened, strings.Join(res.WidenPaths, ", "))
		}
		if took, err := s.ownRedInScope(ctx, p, task, run, res); took || err != nil {
			return err
		}
		if took, err := s.scopeBlocked(ctx, p, task, run, res); took || err != nil {
			return err
		}
		return s.blockAnalysis(ctx, p, run, blockedCause(res.Reason), res.Text)
	}
}

// blockedCause is the stop cause of a blocked result with reason.
func blockedCause(reason model.BlockedReason) model.StopCause {
	switch reason {
	case model.ReasonNeedsDecision:
		return model.StopUndecided
	case model.ReasonNeedsSecret:
		return model.StopSecret
	case model.ReasonEnvBroken:
		return model.StopEnv
	}
	return model.StopOther
}

// verifyRed records the suspect test and nudges a PR worker on, else parks the task behind the test's open fix task
// or pauses it, unless the red is the PR's own (SCENARIOS BR-2, BR-5, BR-15, BR-18).
func (s *Scheduler) verifyRed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) error {
	if took, err := s.ownRedInScope(ctx, p, task, run, res); took || err != nil {
		return err
	}
	key := model.SuspectKey(res.Test)
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeVerifyRed)
	if err != nil {
		return err
	}
	nudge := task.Shape == model.ShapePR && n < VerifyRedNudges
	own, err := s.untracked(ctx, p, task, run, key)
	if err != nil {
		return err
	}
	if own {
		return s.faninFileRed(ctx, p, run, key, res.Text, nudge)
	}
	var fix model.TaskID
	var live []model.TaskID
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
			live, err = liveSuspectFix(ctx, tx, p.Name, key)
			return err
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
		if parked, err := s.parkBehindFix(ctx, p, task, run, live, key); parked || err != nil {
			return err
		}
		detail := PausedDetail + run.Worker.Agent + ": " + verifyRedDetail + key + ": " + res.Text
		_, err := s.toOwnerWith(ctx, p, run, model.TaskPaused, model.StopOther, nil, func(ctx context.Context, tx *store.Tx) (string, error) {
			return detail, tx.AddSuspectWait(ctx, p.Name, key, run.TaskID)
		})
		return err
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeVerifyRed, prompt.Vars{Hint: key}, nil, nil)
}

// untracked reports whether git does not track path in the run's worktree: a file fanin or the machine put there, never
// a project test. Without a worktree or a TrackedFiles branch work the path counts as the project's (SCENARIOS VF-57).
func (s *Scheduler) untracked(ctx context.Context, p config.Project, task model.Task, run model.Run,
	path string) (bool, error) {
	tf, ok := s.d.Branches.(TrackedFiles)
	if !ok {
		return false, nil
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil || !has {
		return false, err
	}
	tracked, err := tf.Tracked(ctx, tree.Path, path)
	if err != nil {
		return false, fmt.Errorf("sched: is %s tracked in %s: %w", path, tree.Path, err)
	}
	return !tracked, nil
}

// faninFileRed handles a verify_red_outside_diff naming a path git does not track: no suspect test and no project
// fix task, the path is named as fanin's own file; the worker is nudged once, then the owner is told.
func (s *Scheduler) faninFileRed(ctx context.Context, p config.Project, run model.Run, path, text string,
	nudge bool) error {
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: red path is untracked, fanin's own file; no project task",
		"path", path)
	if !nudge {
		detail := PausedDetail + run.Worker.Agent + ": " + faninFileDetail + path + ": " + text
		return s.toOwner(ctx, p, run, model.TaskPaused, model.StopOther, detail)
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeVerifyRed)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, s.d.Clock.Now(), TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: nudge %s past untracked %s: %w", run.TaskID, path, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeVerifyRed, prompt.Vars{Hint: path}, nil, nil)
}

// queueSuspectFix creates key's fix task, with digestText of the failed log when one is at hand, on the SuspectRepeats-th naming without a live one; it returns its ID or empty. An open task naming the test, or a lane task that fixes the same test or file is returned instead of a second task (SCENARIOS CH-39); causeKey is the digest cause key or "".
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
	if open, err := openNamingTask(ctx, tx, p.Name, run.TaskID, key); err != nil || open != "" {
		if err != nil {
			return "", err
		}
		return open, linkNamingTask(ctx, tx, p.Name, run, key, open)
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
		"their diff. " + SuspectFixGuide
	if digestText != "" {
		text += "\n\nCI log digest:\n" + digestText
	}
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: title,
		Prompt: text, Priority: model.PriorityHigh, FixLane: true, OwnerTask: true,
		FoundBy: model.FoundByGateOther}); err != nil {
		return "", err
	}
	if err := tx.SetFixCause(ctx, id, cause); err != nil {
		return "", err
	}
	return id, nil
}

// openNamingTask returns an open task of project other than except whose title or text names test, or "".
func openNamingTask(ctx context.Context, tx *store.Tx, project string, except model.TaskID,
	test string) (model.TaskID, error) {
	tasks, err := tx.ProjectTasks(ctx, project)
	if err != nil {
		return "", err
	}
	for _, o := range tasks {
		switch o.State {
		case model.TaskQueued, model.TaskRunning, model.TaskGating, model.TaskPaused:
		default:
			continue
		}
		if o.ID != except && (strings.Contains(o.Title, test) || strings.Contains(o.Prompt, test)) {
			return o.ID, nil
		}
	}
	return "", nil
}

// linkNamingTask makes the reporting task wait on open and records the event that names it.
func linkNamingTask(ctx context.Context, tx *store.Tx, project string, run model.Run, test string,
	open model.TaskID) error {
	if err := tx.AddSuspectWait(ctx, project, test, run.TaskID); err != nil {
		return err
	}
	return appendFixReused(ctx, tx, project, run.TaskID, run.ID, open, test, nil)
}

// appendFixReused records that no fix task was queued for what because open already names it; the verify-red
// suspect match and the ci hold on a red base, which names itself in attrs, share it.
func appendFixReused(ctx context.Context, tx *store.Tx, project string, task model.TaskID, run model.RunID,
	open model.TaskID, what string, attrs model.Attrs) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSuspectTest, Project: project, TaskID: task,
		RunID: run, Detail: fmt.Sprintf(SuspectFixExistsDetail, open, what), Attrs: attrs})
	return err
}

// parkOnPredecessor queues a task again with an after edge on the open predecessors its text names, when it
// reported blocked with PredecessorMarker; it reports whether it did (SCENARIOS BR-8).
func (s *Scheduler) parkOnPredecessor(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	if !strings.Contains(strings.ToLower(res.Text), PredecessorMarker) {
		return false, nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	var ids []string
	after := slices.Clone(task.After)
	for _, d := range model.NamedPredecessors(task.Prompt+"\n"+res.Text, tasks) {
		if d.ID == task.ID || slices.Contains(after, d.ID) {
			continue
		}
		after = append(after, d.ID)
		ids = append(ids, string(d.ID))
	}
	if len(ids) == 0 {
		return false, nil
	}
	detail := ParkedDetail + strings.Join(ids, ", ") + ": " + res.Text
	if err := s.parkAfter(ctx, p, task, run, after, detail); err != nil {
		return false, fmt.Errorf("sched: park %s after %s: %w", task.ID, strings.Join(ids, ", "), err)
	}
	return true, nil
}

// parkAfter queues task again with the waits after, ends run and records task_resumed with detail, in one
// transaction with also, then closes the run's pane; a gating task passes through running.
func (s *Scheduler) parkAfter(ctx context.Context, p config.Project, task model.Task, run model.Run,
	after []model.TaskID, detail string, also ...txWrite) error {
	timers, err := s.taskTimers(ctx, task.ID)
	if err != nil {
		return err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := writeAll(ctx, tx, also); err != nil {
			return err
		}
		if err := tx.SetTaskAfter(ctx, task.ID, after); err != nil {
			return err
		}
		if task.State == model.TaskGating {
			if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, detail); err != nil {
				return err
			}
		}
		if err := tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail); err != nil {
			return err
		}
		if err := endRun(ctx, tx, run.ID, detail); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: p.Name, TaskID: task.ID,
			RunID: run.ID, Detail: detail}); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return err
	}
	s.logFor(p.Name, task.ID, run.ID).InfoContext(ctx, "sched: "+detail, "agent", run.Worker.Agent)
	if run.Worker.Pane != "" {
		s.closePane(ctx, p, run)
	}
	return nil
}

// txWrite is a write that joins another's transaction.
type txWrite func(ctx context.Context, tx *store.Tx) error

// writeAll runs writes in order and stops at the first error.
func writeAll(ctx context.Context, tx *store.Tx, writes []txWrite) error {
	for _, write := range writes {
		if err := write(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}
