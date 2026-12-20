package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ClashContext is the commit status the merge-time backstop posts on a PR head (SCENARIOS CH-37).
	ClashContext = gate.ClashContext
	// ClashDetail leads the detail of a run handed over for a clash.
	ClashDetail = "clash "
	// clashOK is the description of the fanin/clash status of a PR without a clash.
	clashOK = "no clash with another open PR"
	// maxStatusDesc is the longest status description the forges take.
	maxStatusDesc = 140
	// ClashWaitDetail leads the merge_held event that parks the yielding task of a gapless series; %s is the slot, the
	// blockers follow (SCENARIOS CH-45).
	ClashWaitDetail = "clash wait: renumbering %s waits for "
	// ClashResumedDetail leads the clash_detected event that ends the wait.
	ClashResumedDetail = "clash wait over: "
	// clashRenumberNote is the note of a resumed task: main's next number of the series.
	clashRenumberNote = "merge main and renumber to "
)

// ClashChecks reads what open PRs add and posts fanin/clash; nil turns the clash check off (SCENARIOS CH-30).
type ClashChecks interface {
	// AddedFiles lists the paths PR pr of p adds.
	AddedFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
	// BaseFiles lists the paths of p's base branch.
	BaseFiles(ctx context.Context, p config.Project) ([]string, error)
	// PostClash posts fanin/clash on head of PR pr.
	PostClash(ctx context.Context, p config.Project, pr int, head string, state forge.StatusState, desc string) error
}

// clashNote is a clash with the next free number of its series at the time it was read.
type clashNote struct {
	c    clash.Clash
	next string
	// wait are the earlier open PRs of a gapless series the yielding task waits for; none for any other clash.
	wait []clash.Entry
}

// waitText names the PRs a task of a gapless series waits for.
func waitText(wait []clash.Entry) string {
	parts := make([]string, 0, len(wait))
	for _, e := range wait {
		parts = append(parts, fmt.Sprintf("PR #%d of task %s", e.PR, e.Task))
	}
	return strings.Join(parts, ", ") + " to merge or close"
}

// text is the note the yielding worker gets: who it clashes with, on what, and the next free number.
func (n clashNote) text() string {
	text := fmt.Sprintf("your PR adds %s, which clashes with PR #%d of task %s (%s); PR #%d was opened first, so yours yields",
		n.c.YieldPath, n.c.Keep.PR, n.c.Keep.Task, n.c.Slot, n.c.Keep.PR)
	if len(n.wait) > 0 {
		return text + "; the series is gapless: wait for " + waitText(n.wait)
	}
	if n.next != "" {
		text += "; the next free number is " + n.next
	}
	return text
}

// clashSeries parses the numbered series of p with its gapless ones marked.
func clashSeries(p config.Project) ([]clash.Series, error) {
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return nil, fmt.Errorf("sched: project %s clash_series: %w", p.Name, err)
	}
	return clash.MarkGapless(series, p.ClashGapless), nil
}

// clashRead lists the clashes of the open PRs of p that involve PR pr, with the next free number of each.
func (s *Scheduler) clashRead(ctx context.Context, p config.Project, pr int) ([]clashNote, error) {
	series, err := clashSeries(p)
	if err != nil {
		return nil, err
	}
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return nil, err
	}
	var entries []clash.Entry
	for _, o := range open {
		if o.PR == 0 {
			continue
		}
		added, err := s.d.Clashes.AddedFiles(ctx, p, o.PR)
		if err != nil {
			return nil, fmt.Errorf("sched: read what PR #%d of %s adds: %w", o.PR, o.Task, err)
		}
		entries = append(entries, clash.Entry{Task: o.Task, PR: o.PR, Added: added, Ready: o.Ready, Priority: o.Priority})
	}
	var found []clash.Clash
	for _, c := range clash.Detect(series, entries) {
		if c.Keep.PR == pr || c.Yield.PR == pr {
			found = append(found, c)
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	base, err := s.d.Clashes.BaseFiles(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("sched: read the files of %s %s: %w", p.Name, p.Base, err)
	}
	for _, e := range entries {
		base = append(base, e.Added...)
	}
	notes := make([]clashNote, 0, len(found))
	for _, c := range found {
		n := clashNote{c: c, next: clash.NextFree(series, c.Slot, base)}
		if clash.Gapless(series, c.Slot.Series) {
			n.wait = clash.Blockers(series, c.Slot.Series, entries, c.Yield.PR)
		}
		notes = append(notes, n)
	}
	return notes, nil
}

// clashScan checks PR pr of run's task against the other open PRs in the background and tells each yielding worker
// (SCENARIOS CH-30, CH-31); gateRead false skips it. An unreadable listing is logged: the merge-time backstop still stops a clash.
func (s *Scheduler) clashScan(ctx context.Context, p config.Project, run model.Run, pr int, gateRead bool) {
	if s.d.Clashes == nil || !gateRead {
		return
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		notes, err := s.clashRead(ctx, p, pr)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.WarnContext(ctx, "sched: clash check failed", "pr", pr, "err", err)
				return
			}
			if err := s.clashTell(ctx, p, notes, false); err != nil {
				s.fail(ctx, fmt.Errorf("sched: tell the clash of #%d of %s: %w", pr, run.TaskID, err))
			}
		})
	})
}

// clashTell records each clash once per pair and slot and tells the yielding worker; force tells again a clash
// already recorded, as the merge-time backstop does.
func (s *Scheduler) clashTell(ctx context.Context, p config.Project, notes []clashNote, force bool) error {
	for _, n := range notes {
		id := n.c.Yield.Task
		evs, err := s.d.Store.Events(ctx, id)
		if err != nil {
			return fmt.Errorf("sched: read the events of %s: %w", id, err)
		}
		key := n.c.Key()
		seen := slices.ContainsFunc(evs, func(ev model.Event) bool {
			return ev.Type == model.EventClashDetected && ev.Detail == key
		})
		if len(n.wait) > 0 {
			if !seen {
				if err := s.recordClash(ctx, p, id, key, n.text()); err != nil {
					return err
				}
			}
			if err := s.clashPark(ctx, p, id, n, evs); err != nil {
				return err
			}
			continue
		}
		if seen && !force {
			continue
		}
		if !seen {
			if err := s.recordClash(ctx, p, id, key, n.text()); err != nil {
				return err
			}
		}
		if err := s.clashNudge(ctx, p, id, n); err != nil {
			return err
		}
	}
	return nil
}

// recordClash appends the one clash_detected event of a pair and slot to the yielding task, with the note it was told.
func (s *Scheduler) recordClash(ctx context.Context, p config.Project, id model.TaskID, key, note string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventClashDetected, Project: p.Name, TaskID: id,
			Detail: key, Attrs: model.Attrs{model.AttrNote: note}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the clash of %s: %w", id, err)
	}
	return nil
}

// clashNudge puts the note into the yielding worker's session, or into the next run's prompt when its run has
// reported and is over
// (SCENARIOS CH-35, CH-36).
func (s *Scheduler) clashNudge(ctx context.Context, p config.Project, id model.TaskID, n clashNote) error {
	return s.clashNudgeText(ctx, p, id, n.text())
}

// clashNudgeText is clashNudge for a note already written.
func (s *Scheduler) clashNudgeText(ctx context.Context, p config.Project, id model.TaskID, note string) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if task.State.Terminal() || len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	switch run.State {
	case model.RunWorking, model.RunStalled:
		return s.nudgeWith(ctx, p, run, prompt.NudgeClash, prompt.Vars{Hint: note}, nil, nil)
	case model.RunReported:
		return s.handOverWith(ctx, p, run, ClashDetail+note, model.RolloverClash, model.TaskPaused,
			handOpts{notes: []string{note}})
	}
	s.logFor(p.Name, id, run.ID).WarnContext(ctx, "sched: clash note not delivered: the run is not live or reported",
		"run_state", run.State, "note", note)
	return nil
}

// clashBackstop reads the clashes in which j's PR is the later one; the merge waits for the worker to renumber.
func (s *Scheduler) clashBackstop(ctx context.Context, j mergeJob, head string) (mergeEnd, bool) {
	if s.d.Clashes == nil {
		return mergeEnd{}, false
	}
	notes, err := s.clashRead(ctx, j.p, j.pr)
	if err != nil {
		return mergeEnd{err: fmt.Errorf("check %s for clashes: %w", j.ref(), err)}, true
	}
	var mine []clashNote
	for _, n := range notes {
		if n.c.Yield.PR == j.pr {
			mine = append(mine, n)
		}
	}
	state, desc := forge.StatusSuccess, clashOK
	if len(mine) > 0 {
		state = forge.StatusFailure
		desc = "clash with #" + strconv.Itoa(mine[0].c.Keep.PR) + ": " + mine[0].c.Slot.String()
	}
	if err := s.d.Clashes.PostClash(ctx, j.p, j.pr, head, state, strings.TrimSpace(desc[:min(len(desc), maxStatusDesc)])); err != nil {
		return mergeEnd{err: fmt.Errorf("post %s on %s: %w", ClashContext, j.ref(), err)}, true
	}
	if len(mine) == 0 {
		return mergeEnd{}, false
	}
	return mergeEnd{clashed: mine}, true
}
