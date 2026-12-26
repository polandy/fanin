package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	// FixWaitDetail leads the task_resumed detail of a task parked behind the open fix of its red (SCENARIOS BR-15, GH-101).
	FixWaitDetail = "fix wait: "
	// fixWaitRed and fixWaitMerge enclose the fix task IDs in that detail.
	fixWaitRed   = " is red outside the diff; waits for fix task "
	fixWaitMerge = " to merge, then merge origin/%s, run verify and push"
	// fixWaitKeyMax is how many characters of the red's key the detail keeps, so the stored detail never loses the IDs.
	fixWaitKeyMax = 120
)

// parkBehindFix queues task again behind the open fix tasks of its red key, which join the fix lane, without a
// question; false when one of them
// waits on task, task waited for one of them before, or key is red again after its fix merged (SCENARIOS BR-15, BR-16).
func (s *Scheduler) parkBehindFix(ctx context.Context, p config.Project, task model.Task, run model.Run,
	fixes []model.TaskID, key string) (bool, error) {
	if len(fixes) == 0 {
		return false, nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	key = model.CapText(key, fixWaitKeyMax)
	waited, err := s.waitedOnFix(ctx, task.ID, tasks, fixes, key)
	if err != nil || waited {
		return false, err
	}
	waiting, err := s.waitersOf(ctx, p, tasks, task.ID)
	if err != nil {
		return false, err
	}
	after := slices.Clone(task.After)
	for _, fix := range fixes {
		if waiting[fix] {
			return false, nil
		}
		if !slices.Contains(after, fix) {
			after = append(after, fix)
		}
	}
	ids := joinIDs(fixes, ", ")
	detail := FixWaitDetail + key + fixWaitRed + ids + fmt.Sprintf(fixWaitMerge, p.Base)
	lane := func(ctx context.Context, tx *store.Tx) error { return joinFixLane(ctx, tx, fixes) }
	if err := s.parkAfter(ctx, p, task, run, after, detail, lane); err != nil {
		return false, fmt.Errorf("sched: park %s on fix task %s: %w", task.ID, ids, err)
	}
	return true, nil
}

// joinFixLane puts ids and every unfinished task they wait after in the fix lane, predecessors first, so the open PR of
// the task that waits on them never keeps them from starting; a duplicate stays behind its lane task (SCENARIOS BR-17).
func joinFixLane(ctx context.Context, tx *store.Tx, ids []model.TaskID) error {
	seen := map[model.TaskID]bool{}
	var join func(id model.TaskID) error
	join = func(id model.TaskID) error {
		if seen[id] {
			return nil
		}
		seen[id] = true
		t, err := tx.TaskRef(ctx, id)
		if err != nil {
			return err
		}
		for _, o := range awaitedBy(t) {
			if err := join(o); err != nil {
				return err
			}
		}
		if ended(t) || t.FixLane || t.DuplicateOf != "" {
			return nil
		}
		_, _, err = tx.EnterFixLane(ctx, id, t.Prompt != "", model.CauseOfText("", t.Title+"\n"+t.Prompt), true)
		return err
	}
	for _, id := range ids {
		if err := join(id); err != nil {
			return err
		}
	}
	return nil
}

// awaitedBy lists the tasks whose end lets t start: its replacement, the task it duplicates or its after waits.
func awaitedBy(t model.Task) []model.TaskID {
	switch {
	case t.Superseded():
		return []model.TaskID{t.SupersededBy}
	case ended(t):
		return nil
	case t.DuplicateOf != "":
		return []model.TaskID{t.DuplicateOf}
	}
	return t.After
}

// ended reports whether t needs no further run: it is terminal or merged.
func ended(t model.Task) bool { return t.State.Terminal() || t.State == model.TaskPostMerge }

// waitedOnFix reports whether the events of task id hold a fix wait for one of fixes, or one for key whose fix merged.
func (s *Scheduler) waitedOnFix(ctx context.Context, id model.TaskID, tasks []model.Task, fixes []model.TaskID,
	key string) (bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventTaskResumed)
	if err != nil {
		return false, fmt.Errorf("sched: read the fix waits of %s: %w", id, err)
	}
	merged := map[model.TaskID]bool{}
	for _, t := range tasks {
		merged[t.ID] = t.State == model.TaskDone || t.State == model.TaskPostMerge
	}
	for _, ev := range evs {
		was, ids := fixWaitOf(ev.Detail)
		for _, fix := range ids {
			if slices.Contains(fixes, fix) {
				return true, nil
			}
			if was != key {
				continue
			}
			done, live := merged[fix]
			if !live {
				if done, err = s.archivedDone(ctx, fix); err != nil {
					return false, err
				}
			}
			if done {
				return true, nil
			}
		}
	}
	return false, nil
}

// archivedDone reports whether archived task id ended done; an unknown id did not (SCENARIOS BR-19).
func (s *Scheduler) archivedDone(ctx context.Context, id model.TaskID) (bool, error) {
	t, err := s.d.Store.TaskRef(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read the fix task %s: %w", id, err)
	}
	return t.State == model.TaskDone, nil
}

// fixWaitOf reads the key and the fix tasks of a fix wait detail; no tasks for any other detail.
func fixWaitOf(detail string) (string, []model.TaskID) {
	rest, ok := strings.CutPrefix(detail, FixWaitDetail)
	i := strings.LastIndex(rest, fixWaitRed)
	if !ok || i < 0 {
		return "", nil
	}
	list, _, _ := strings.Cut(rest[i+len(fixWaitRed):], " to merge")
	var ids []model.TaskID
	for id := range strings.SplitSeq(list, ", ") {
		ids = append(ids, model.TaskID(id))
	}
	return rest[:i], ids
}

// waitersOf is id and every task of tasks that waits on it, directly or through a chain: by an after wait, as a
// duplicate, queued behind a ci hold that id lifts, or paused on a suspect test that id fixes (SCENARIOS BR-16).
func (s *Scheduler) waitersOf(ctx context.Context, p config.Project, tasks []model.Task,
	id model.TaskID) (map[model.TaskID]bool, error) {
	direct := map[model.TaskID][]model.TaskID{}
	paused := map[model.TaskID]bool{}
	for _, t := range tasks {
		paused[t.ID] = t.State == model.TaskPaused
		on, err := s.waitsOf(ctx, p, t)
		if err != nil {
			return nil, err
		}
		for _, o := range on {
			direct[o] = append(direct[o], t.ID)
		}
	}
	out := map[model.TaskID]bool{id: true}
	for next := []model.TaskID{id}; len(next) > 0; next = next[1:] {
		suspects, err := s.d.Store.FixWaiters(ctx, next[0])
		if err != nil {
			return nil, fmt.Errorf("sched: read the tasks waiting on %s: %w", next[0], err)
		}
		suspects = slices.DeleteFunc(suspects, func(w model.TaskID) bool { return !paused[w] })
		for _, w := range append(suspects, direct[next[0]]...) {
			if !out[w] {
				out[w] = true
				next = append(next, w)
			}
		}
	}
	return out, nil
}

// waitsOf lists the tasks t waits on by its own row or the ci holds that keep it queued; a superseded task stands for
// its replacement.
func (s *Scheduler) waitsOf(ctx context.Context, p config.Project, t model.Task) ([]model.TaskID, error) {
	if t.Superseded() {
		return []model.TaskID{t.SupersededBy}, nil
	}
	if t.State.Terminal() {
		return nil, nil
	}
	on := slices.Clone(t.After)
	if t.DuplicateOf != "" {
		on = append(on, t.DuplicateOf)
	}
	if t.State != model.TaskQueued {
		return on, nil
	}
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	for _, h := range holds {
		if h.Kind == model.HoldCI && h.FixTask != "" && h.FixTask != t.ID {
			on = append(on, h.FixTask)
		}
	}
	return on, nil
}

// liveSuspectFix is the newest unfinished fix task of the suspect test key as a list; empty when it has none.
func liveSuspectFix(ctx context.Context, tx *store.Tx, project, key string) ([]model.TaskID, error) {
	rows, err := tx.SuspectTests(ctx, project, key)
	if err != nil {
		return nil, err
	}
	tasks, err := tx.ProjectTasks(ctx, project)
	if err != nil {
		return nil, err
	}
	for _, r := range slices.Backward(rows) {
		if slices.ContainsFunc(tasks, func(t model.Task) bool { return t.ID == r.FixTask && !t.State.Terminal() }) {
			return []model.TaskID{r.FixTask}, nil
		}
	}
	return nil, nil
}

// parkRedOnFix parks the task of a repeated CI red behind the open fix-lane tasks that cover every failing test of
// PR pr's failed log, which must hold each of the failed checks; it reports whether it parked (SCENARIOS GH-101).
func (s *Scheduler) parkRedOnFix(ctx context.Context, p config.Project, run model.Run, pr int,
	failed []string) (bool, error) {
	tests := failingNames(s.ciDigest(ctx, p, run, pr), failed)
	if len(tests) == 0 {
		return false, nil
	}
	var fixes []model.TaskID
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		fixes, err = laneFixesOf(ctx, tx, p.Name, run.TaskID, tests)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: read the fix tasks of the red of %s: %w", run.TaskID, err)
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	return s.parkBehindFix(ctx, p, task, run, fixes, strings.Join(tests, ", "))
}

// failingNames are the sorted top-level names of every failing test of d; nil when a job names none, the log or the
// list may be cut, or d lacks one of the failed checks, so a red nobody fixes never counts as covered.
func failingNames(d digest.Digest, failed []string) []string {
	ids := d.Tests()
	if d.Cut || len(ids) >= digest.MaxTests || !holdsChecks(d, failed) ||
		slices.ContainsFunc(d.Jobs, func(j digest.Job) bool { return len(j.Tests) == 0 }) {
		return nil
	}
	return model.FixCause{}.WithTests(ids...).Tests
}

// holdsChecks reports whether d has a job for each of the failed checks; false for none and for a name that failed
// twice, as in two workflows, since a job does not say which one it is.
func holdsChecks(d digest.Digest, failed []string) bool {
	names := slices.Compact(slices.Sorted(slices.Values(failed)))
	return len(names) > 0 && len(names) == len(failed) && !slices.ContainsFunc(names, func(name string) bool {
		return !slices.ContainsFunc(d.Jobs, func(j digest.Job) bool { return j.Name == name })
	})
}

// laneFixesOf lists the open fix-lane tasks of project other than except that cover tests, one per test and without
// repeats; nil when a test has none.
func laneFixesOf(ctx context.Context, tx *store.Tx, project string, except model.TaskID,
	tests []string) ([]model.TaskID, error) {
	tasks, err := tx.ProjectTasks(ctx, project)
	if err != nil {
		return nil, err
	}
	covers := map[string]model.TaskID{}
	for _, t := range tasks {
		if t.ID == except || !t.FixLane || t.DuplicateOf != "" || t.State.Terminal() {
			continue
		}
		cause, _, err := tx.FixCause(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		for _, name := range tests {
			if covers[name] == "" && (slices.Contains(cause.Tests, name) || namesWord(t.Title+"\n"+t.Prompt, name)) {
				covers[name] = t.ID
			}
		}
	}
	var fixes []model.TaskID
	for _, name := range tests {
		fix := covers[name]
		if fix == "" {
			return nil, nil
		}
		if !slices.Contains(fixes, fix) {
			fixes = append(fixes, fix)
		}
	}
	return fixes, nil
}

// namesWord reports whether text holds name with no letter, digit or underscore right before or after it.
func namesWord(text, name string) bool {
	inWord := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		next, _ := utf8.DecodeRuneInString(text[end:])
		if !inWord(before) && !inWord(next) {
			return true
		}
		from = end
	}
}
