package sched

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// PRChanges lists the paths PR pr of p changes; a PRViews that also implements it feeds the overlap ranking
// (SCENARIOS CH-25).
type PRChanges interface {
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// The overlap cache's ages (SCENARIOS CH-41): an active PR's files are read again OverlapRefresh after the last
// request, and rank only while younger than OverlapFresh.
const (
	OverlapRefresh = time.Minute
	OverlapFresh   = 5 * OverlapRefresh
)

// filesUnreadable is logged once per failed read of an active PR's changed files.
const filesUnreadable = "sched: changed files of an active PR unreadable, ranking without them"

// prKey names one PR of one project.
type prKey struct {
	project string
	pr      int
}

// prFiles is what the loop knows of an active PR's changed files: read is zero until a read answered, asked is
// when the last read was requested and reading marks one in flight.
type prFiles struct {
	files   []string
	read    time.Time
	asked   time.Time
	reading bool
}

// overlapping returns the ready tasks whose allowed paths match a file an active PR of the project changes; a fix
// lane task, a task continuing a PR and a task without allowed paths never overlap. It reads only the cache: a
// missing, stale or unreadable entry defers none, and its read is requested off the loop (SCENARIOS CH-25, CH-41).
func (s *Scheduler) overlapping(ctx context.Context, p config.Project, ready []model.Task, open []model.OpenPR,
	fixes map[model.TaskID]bool) map[model.TaskID]bool {
	read, ok := s.d.PRs.(PRChanges)
	if !ok {
		return nil
	}
	now := s.d.Clock.Now()
	var active []int
	for _, o := range open {
		if readsFiles(o) {
			active = append(active, o.PR)
		}
	}
	for k := range s.changed {
		if k.project == p.Name && !slices.Contains(active, k.pr) {
			delete(s.changed, k)
		}
	}
	for _, pr := range active {
		if e := s.changed[prKey{project: p.Name, pr: pr}]; !e.reading && (e.asked.IsZero() || now.Sub(e.asked) >= OverlapRefresh) {
			s.refreshFiles(ctx, p, pr, read)
		}
	}
	var cands []model.Task
	for _, t := range ready {
		if len(t.AllowedPaths) > 0 && t.PR == 0 && !fixes[t.ID] {
			cands = append(cands, t)
		}
	}
	if len(cands) == 0 {
		return nil
	}
	out := map[model.TaskID]bool{}
	for _, o := range open {
		e, ok := s.changed[prKey{project: p.Name, pr: o.PR}]
		if o.Class != model.ClassActive || !ok || e.read.IsZero() || now.Sub(e.read) >= OverlapFresh {
			continue
		}
		for _, t := range cands {
			if t.ID != o.Task && slices.ContainsFunc(e.files, func(f string) bool {
				return slices.ContainsFunc(t.AllowedPaths, func(a string) bool { return scope.Match(a, f) })
			}) {
				out[t.ID] = true
			}
		}
	}
	return out
}

// readsFiles is true for a PR whose changed files the cache keeps: an active one, or one that waits on the owner.
func readsFiles(o model.OpenPR) bool {
	return (o.Class == model.ClassActive || o.AwaitsOwner) && o.PR != 0
}

// reservedFiles returns the cached changed files of PR pr of a holder that waits on the owner, with read false while
// no fresh read answered; a missing or old entry is read again off the loop (SCENARIOS CH-41, CH-108).
func (s *Scheduler) reservedFiles(ctx context.Context, p config.Project, pr int) ([]string, bool) {
	read, ok := s.d.PRs.(PRChanges)
	if !ok {
		return nil, false
	}
	now := s.d.Clock.Now()
	e := s.changed[prKey{project: p.Name, pr: pr}]
	if !e.reading && (e.asked.IsZero() || now.Sub(e.asked) >= OverlapRefresh) {
		s.refreshFiles(ctx, p, pr, read)
	}
	if e.read.IsZero() || now.Sub(e.read) >= OverlapFresh {
		return nil, false
	}
	return e.files, true
}

// refreshFiles reads PR pr's changed files in the background and posts the answer to the loop (SCENARIOS CH-41).
func (s *Scheduler) refreshFiles(ctx context.Context, p config.Project, pr int, read PRChanges) {
	key := prKey{project: p.Name, pr: pr}
	e := s.changed[key]
	e.reading, e.asked = true, s.d.Clock.Now()
	s.changed[key] = e
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		files, err := read.PRFiles(ctx, p, pr)
		s.post(ctx, func(ctx context.Context) { s.filesRead(ctx, log, key, files, err) })
	})
}

// filesRead stores a read of changed files; a failed one drops the entry's files and is logged once.
func (s *Scheduler) filesRead(ctx context.Context, log *slog.Logger, key prKey, files []string, err error) {
	e, ok := s.changed[key]
	if !ok {
		return
	}
	e.reading = false
	if err != nil {
		e.files, e.read = nil, time.Time{}
		log.WarnContext(ctx, filesUnreadable, "pr", key.pr, "err", err)
	} else {
		e.files, e.read = files, s.d.Clock.Now()
	}
	s.changed[key] = e
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}
