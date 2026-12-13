package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// clashWaiting reports whether the latest of the events of a task parks it on a gapless series and no resume follows.
func clashWaiting(evs []model.Event) bool {
	for _, ev := range slices.Backward(evs) {
		switch {
		case ev.Type == model.EventClashDetected && strings.HasPrefix(ev.Detail, ClashResumedDetail):
			return false
		case ev.Type == model.EventMergeHeld && strings.HasPrefix(ev.Detail, clashWaitPrefix):
			return true
		}
	}
	return false
}

// clashWaitPrefix is what every ClashWaitDetail starts with.
var clashWaitPrefix = strings.SplitN(ClashWaitDetail, "%s", 2)[0]

// clashPark parks the yielding task of a gapless series: it appends one merge_held event naming the PRs it waits
// for and tells the worker nothing, so no question and no gap number (SCENARIOS CH-45); a task already parked stays.
func (s *Scheduler) clashPark(ctx context.Context, p config.Project, id model.TaskID, n clashNote,
	evs []model.Event) error {
	if clashWaiting(evs) {
		return nil
	}
	ev := model.Event{Type: model.EventMergeHeld, Project: p.Name, TaskID: id,
		Detail: fmt.Sprintf(ClashWaitDetail, n.c.Slot) + waitText(n.wait)}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	if len(runs) > 0 {
		ev.RunID = runs[len(runs)-1].ID
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: park %s on its clash: %w", id, err)
	}
	s.logFor(p.Name, id, ev.RunID).InfoContext(ctx, "sched: "+ev.Detail)
	return nil
}

// clashResume is one task that left its wait: note says how to renumber, empty when its number is free.
type clashResume struct {
	task model.TaskID
	note string
}

// clashResumeScan reads, in the background, which parked tasks of p have no earlier PR left in their gapless series
// and resumes them (SCENARIOS CH-45); an unreadable listing is logged and the next merge retries.
func (s *Scheduler) clashResumeScan(ctx context.Context, p config.Project) {
	if s.d.Clashes == nil {
		return
	}
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		res, err := s.clashResumeRead(ctx, p)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.WarnContext(ctx, "sched: clash wait check failed", "err", err)
				return
			}
			for _, r := range res {
				if err := s.clashResumeTell(ctx, p, r); err != nil {
					s.fail(ctx, fmt.Errorf("sched: resume %s from its clash wait: %w", r.task, err))
				}
			}
		})
	})
}

// clashResumeRead lists the parked tasks of p whose gapless series has no earlier open PR left, in PR-open order.
func (s *Scheduler) clashResumeRead(ctx context.Context, p config.Project) ([]clashResume, error) {
	series, err := clashSeries(p)
	if err != nil {
		return nil, err
	}
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return nil, err
	}
	var entries []clash.Entry
	var waiting []model.OpenPR
	for _, o := range open {
		if o.PR == 0 {
			continue
		}
		evs, err := s.d.Store.Events(ctx, o.Task)
		if err != nil {
			return nil, fmt.Errorf("sched: read the events of %s: %w", o.Task, err)
		}
		if clashWaiting(evs) {
			waiting = append(waiting, o)
		}
		added, err := s.d.Clashes.AddedFiles(ctx, p, o.PR)
		if err != nil {
			return nil, fmt.Errorf("sched: read what PR #%d of %s adds: %w", o.PR, o.Task, err)
		}
		entries = append(entries, clash.Entry{Task: o.Task, PR: o.PR, Added: added, Ready: o.Ready, Priority: o.Priority})
	}
	if len(waiting) == 0 {
		return nil, nil
	}
	slices.SortFunc(waiting, func(a, b model.OpenPR) int { return a.PR - b.PR })
	base, err := s.d.Clashes.BaseFiles(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("sched: read the files of %s %s: %w", p.Name, p.Base, err)
	}
	var out []clashResume
	for _, w := range waiting {
		if r, ok := clashResumeOf(series, w, entries, base); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// clashResumeOf decides whether the parked PR w may go on: no earlier open PR adds to a gapless series w adds to.
func clashResumeOf(series []clash.Series, w model.OpenPR, entries []clash.Entry, base []string) (clashResume, bool) {
	var own clash.Entry
	var others []string
	for _, e := range entries {
		if e.PR == w.PR {
			own = e
		} else {
			others = append(others, e.Added...)
		}
	}
	out := clashResume{task: w.Task}
	for _, sr := range series {
		pat := sr.Pattern()
		if !clash.Gapless(series, pat) {
			continue
		}
		nums := clash.Numbered(series, pat, own.Added)
		if len(nums) == 0 {
			continue
		}
		if len(clash.Blockers(series, pat, entries, w.PR)) > 0 {
			return clashResume{}, false
		}
		slot := clash.Slot{Series: pat, Number: strings.Repeat("0", len(nums[0]))}
		next := clash.NextFree(series, slot, append(slices.Clone(base), others...))
		if !slices.Contains(nums, next) {
			out.note = clashRenumberNote + next
		}
	}
	return out, true
}

// clashResumeTell ends the wait of r.task with one clash_detected event and tells its worker the number.
func (s *Scheduler) clashResumeTell(ctx context.Context, p config.Project, r clashResume) error {
	evs, err := s.d.Store.Events(ctx, r.task)
	if err != nil {
		return fmt.Errorf("sched: read the events of %s: %w", r.task, err)
	}
	if !clashWaiting(evs) {
		return nil
	}
	detail := ClashResumedDetail + cmp.Or(r.note, "its number is free")
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventClashDetected, Project: p.Name, TaskID: r.task,
			Detail: detail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the end of the clash wait of %s: %w", r.task, err)
	}
	s.logFor(p.Name, r.task, "").InfoContext(ctx, "sched: "+detail)
	if r.note == "" {
		return nil
	}
	return s.clashNudgeText(ctx, p, r.task, r.note)
}
