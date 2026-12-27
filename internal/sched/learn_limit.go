package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// The reasons a learn task is not queued (SCENARIOS LR-25 to LR-28).
const (
	skipOpen    = "limit_open"
	skipWeek    = "limit_week"
	skipTokens  = "limit_tokens"
	skipBreaker = "breaker"
)

const (
	learnWeek = 7 * 24 * time.Hour
	// breakerTasks is how many bad learn tasks in a row open the breaker; breakerWindows is how long it stays open.
	breakerTasks   = 2
	breakerWindows = 4

	learnSkippedLog  = "sched: learn task not queued"
	breakerNote      = "%s: the last two learn tasks failed or did not help, so no learn task is queued until %s"
	revertMergedNote = "%s: the revert of the learned %s fix merged (%s)"
)

// learnSkip is why a limit forbids a learn task; the zero value forbids nothing.
type learnSkip struct {
	reason string
	// until is when the breaker closes.
	until time.Time
}

// learnLimit names the limit that forbids one more learn task of p; judged is a task being judged ineffective in tx,
// "" for none (SCENARIOS LR-25 to LR-28).
func learnLimit(ctx context.Context, tx *store.Tx, p config.Project, judged model.TaskID) (learnSkip, error) {
	ends, err := tx.LearnEnds(ctx, p.Name, breakerTasks)
	if err != nil {
		return learnSkip{}, err
	}
	bad := func(e store.LearnEnd) bool {
		return e.State == model.TaskFailed || e.State == model.TaskCanceled ||
			e.Verdict == model.VerdictIneffective || e.TaskID == judged
	}
	if len(ends) == breakerTasks && !slices.ContainsFunc(ends, func(e store.LearnEnd) bool { return !bad(e) }) {
		if until := ends[0].At.Add(breakerWindows * p.Lessons.Window.Std()); tx.Now().Before(until) {
			return learnSkip{reason: skipBreaker, until: until}, nil
		}
	}
	load, err := tx.LearnLoad(ctx, p.Name, tx.Now().Add(-learnWeek))
	switch {
	case err != nil:
		return learnSkip{}, err
	case load.Open >= p.Learn.MaxOpen:
		return learnSkip{reason: skipOpen}, nil
	case load.Created >= p.Learn.MaxPerWeek:
		return learnSkip{reason: skipWeek}, nil
	case load.Tokens >= p.Learn.MaxTokensPerWeek:
		return learnSkip{reason: skipTokens}, nil
	}
	return learnSkip{}, nil
}

// learnSkipped logs skip once per cause and day and tells the owner once when the breaker is open.
func (s *Scheduler) learnSkipped(ctx context.Context, p config.Project, cause string, skip learnSkip) {
	if skip.reason == "" {
		return
	}
	if day := s.d.Clock.Now().UTC().Format(time.DateOnly); day != s.learnSkipDay {
		s.learnSkipDay, s.learnSkips = day, map[string]bool{}
	}
	if skip.reason == skipBreaker {
		s.learnBreakerNote(ctx, p, skip.until)
	}
	key := p.Name + "|" + cause + "|" + skip.reason
	if s.learnSkips[key] {
		return
	}
	s.learnSkips[key] = true
	s.logFor(p.Name, "", "").InfoContext(ctx, learnSkippedLog, "cause", cause, "reason", skip.reason)
}

// learnBreakerNote tells the owner once per open breaker of p that nothing is queued until until.
func (s *Scheduler) learnBreakerNote(ctx context.Context, p config.Project, until time.Time) {
	if s.learnNoted[p.Name].Equal(until) {
		return
	}
	if s.learnNoted == nil {
		s.learnNoted = map[string]time.Time{}
	}
	s.learnNoted[p.Name] = until
	at := until.UTC().Format(time.RFC3339)
	n := notify.Note{Project: p.Name, Text: fmt.Sprintf(breakerNote, p.Name, at), Key: "learn-breaker/" + p.Name,
		State: at}
	if err := s.d.Notify.Notify(ctx, n); err != nil {
		s.logFor(p.Name, "", "").ErrorContext(ctx, "sched: breaker note failed", "err", err)
	}
}

// noteRevertMerged tells the owner that the merged task of j was a learn revert; an unreadable task is logged.
func (s *Scheduler) noteRevertMerged(ctx context.Context, j mergeJob) {
	rows, err := s.d.Store.LearnMerged(ctx, j.p.Name)
	if err != nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx, "sched: learn rows unreadable; no revert note",
			"err", err)
		return
	}
	i := slices.IndexFunc(rows, func(r model.LearnRow) bool {
		return r.TaskID == j.run.TaskID && r.Kind == model.LearnRevert
	})
	if i < 0 {
		return
	}
	n := notify.Note{Project: j.p.Name, TaskID: j.run.TaskID, Key: "learn-revert/" + string(j.run.TaskID),
		State: "merged", Text: fmt.Sprintf(revertMergedNote, j.p.Name, rows[i].Cause, j.run.TaskID)}
	if err := s.d.Notify.Notify(ctx, n); err != nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).ErrorContext(ctx, "sched: revert note failed", "err", err)
	}
}
