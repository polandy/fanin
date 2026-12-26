package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	parkedAct  = "Resolve the parked PRs"
	parkedKeep = model.ParkedKeep
)

// fixParks are the states in which a fix-lane task is parked.
var fixParks = []model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed}

// watchFixPark is watchParked for the fix lane alone, which the ceiling pass of nextTask leaves untouched.
func (s *Admission) watchFixPark(ctx context.Context, p config.Project) error {
	return s.watchParked(ctx, p, nil, "", false)
}

// watchParked asks the owner when the project's parked PRs reached max_parked_prs, a ready task is refused for it
// (ceilingTask) and a parked PR waits for the owner without its own open question, and when a fix-lane task parks,
// naming the chain it blocks; it closes each question once its cause is gone (SCENARIOS CH-8).
func (s *Admission) watchParked(ctx context.Context, p config.Project, open []model.OpenPR,
	ceilingTask model.TaskID, ceilingPass bool) error {
	if s.d.Owner == nil {
		return nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open questions of %s: %w", p.Name, err)
	}
	v, err := s.host.view(ctx, p)
	if err != nil {
		return err
	}
	tasks := v.tasks
	need := ownerParked(open, qs)
	text := func() string { return ceilingText(p, open, need) }
	if capped := model.OwnerCapped(open, limits(p)); len(capped) > 0 {
		need, text = capped, func() string { return ownerCapText(p, capped) }
	}
	asked, err := s.closeParks(ctx, p, qs, tasks, ceilingTask != "" && len(need) > 0 || !ceilingPass)
	if err != nil {
		return err
	}
	if ceilingPass && ceilingTask != "" && len(need) > 0 && !s.askedCeiling(tasks, asked) &&
		!s.keptWaiting(ctx, ceilingTask, tasks) {
		if err := s.askParked(ctx, p, ceilingTask, text(), parkedAct); err != nil {
			return err
		}
	}
	for _, t := range tasks {
		if t.FixLane && slices.Contains(fixParks, t.State) && !asked[t.ID] && !s.keptWaiting(ctx, t.ID, tasks) {
			if err := s.askFixPark(ctx, p, t); err != nil {
				return err
			}
		}
	}
	return nil
}

// closeParks closes each parked question of p whose cause is gone and returns the tasks still asked about; a
// question of a fix-lane task stays while the task parks, any other while keep holds.
func (s *Admission) closeParks(ctx context.Context, p config.Project, qs []model.OwnerQuestion, tasks []model.Task,
	keepCeiling bool) (map[model.TaskID]bool, error) {
	asked := map[model.TaskID]bool{}
	for _, q := range qs {
		if q.Project != p.Name || q.Kind != model.QuestionParked {
			continue
		}
		asked[q.TaskID] = true
		keep := keepCeiling
		for _, t := range tasks {
			if t.ID == q.TaskID && t.FixLane {
				keep = slices.Contains(fixParks, t.State)
			}
		}
		if !keep {
			if err := s.d.Owner.ClosePark(ctx, q.TaskID); err != nil {
				return nil, fmt.Errorf("sched: close the parked question of %s: %w", q.TaskID, err)
			}
			delete(asked, q.TaskID)
		}
	}
	return asked, nil
}

// askFixPark asks the owner about the parked fix-lane task t, read again first: a task resumed since the pass began
// is not asked about, and a pause already asked about (same revision) is not asked twice.
func (s *Admission) askFixPark(ctx context.Context, p config.Project, t model.Task) error {
	cur, err := s.d.Store.Task(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("sched: read task %s before asking about its park: %w", t.ID, err)
	}
	if !slices.Contains(fixParks, cur.State) {
		return nil
	}
	asked, err := s.askedAt(ctx, cur)
	if err != nil || asked {
		return err
	}
	if live, err := s.holdFixLive(ctx, cur); err != nil || live {
		return err
	}
	if open, err := s.hasOpenQuestion(ctx, cur.ID); err != nil || open {
		return err
	}
	t = cur
	text, err := s.fixParkText(ctx, p, t)
	if err != nil {
		return err
	}
	return s.askParked(ctx, p, t.ID, text, "Unpark "+string(t.ID))
}

// hasOpenQuestion reports whether task has an open question of any kind, which already asks the owner about it.
func (s *Admission) hasOpenQuestion(ctx context.Context, task model.TaskID) (bool, error) {
	_, err := s.d.Store.OpenTaskQuestion(ctx, task)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read the open question of %s before asking about its park: %w", task, err)
	}
	return true, nil
}

// holdFixLive reports whether t waits only on base checks of an active ci hold whose fix task is another task that
// is queued, running or gating: the hold lifts itself, so no question is asked (SCENARIOS GH-82).
func (s *Admission) holdFixLive(ctx context.Context, t model.Task) (bool, error) {
	waits, err := s.d.Store.TaskSuspectWaits(ctx, t.ID)
	if err != nil || len(waits) == 0 {
		return false, err
	}
	if slices.ContainsFunc(waits, func(k string) bool { return !strings.HasPrefix(k, model.HoldCheckKey) }) {
		return false, nil
	}
	holds, err := s.d.Store.Holds(ctx, t.Project)
	if err != nil {
		return false, fmt.Errorf("sched: read the holds of %s: %w", t.Project, err)
	}
	for _, h := range holds {
		if h.Kind != model.HoldCI || h.FixTask == "" || h.FixTask == t.ID {
			continue
		}
		fix, err := s.d.Store.Task(ctx, h.FixTask)
		if err != nil {
			return false, fmt.Errorf("sched: read fix task %s of ci hold %s: %w", h.FixTask, h.ID, err)
		}
		if slices.Contains([]model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating}, fix.State) {
			return true, nil
		}
	}
	return false, nil
}

// keptWaiting reports whether the owner's newest parked answer for task is Keep waiting and the task is unchanged
// since it was asked, so the same question stays closed until something moves.
func (s *Admission) keptWaiting(ctx context.Context, task model.TaskID, tasks []model.Task) bool {
	qs, err := s.d.Store.TaskQuestions(ctx, task)
	if err != nil {
		s.logFor("", task, "").WarnContext(ctx, "sched: read the parked answers, asking again", "err", err)
		return false
	}
	for i := len(qs) - 1; i >= 0; i-- {
		q := qs[i]
		if q.Kind != model.QuestionParked {
			continue
		}
		if q.Answer != parkedKeep {
			return false
		}
		return slices.ContainsFunc(tasks, func(t model.Task) bool { return t.ID == task && t.Revision == q.TaskRevision })
	}
	return false
}

// askedAt reports whether a parked question was already asked for t at its current revision.
func (s *Admission) askedAt(ctx context.Context, t model.Task) (bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, t.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the parked questions of %s: %w", t.ID, err)
	}
	return slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool {
		return q.Kind == model.QuestionParked && q.TaskRevision == t.Revision
	}), nil
}

// askedCeiling reports whether an open parked question belongs to no fix-lane task, so it is the ceiling's.
func (s *Admission) askedCeiling(tasks []model.Task, asked map[model.TaskID]bool) bool {
	for id := range asked {
		if !slices.ContainsFunc(tasks, func(t model.Task) bool { return t.ID == id && t.FixLane }) {
			return true
		}
	}
	return false
}

func (s *Admission) askParked(ctx context.Context, p config.Project, task model.TaskID, text, act string) error {
	if _, err := s.d.Owner.AskNote(ctx, parkedQuestion(p.Name, task, text, act)); err != nil {
		return fmt.Errorf("sched: ask the owner about the parked PRs of %s: %w", p.Name, err)
	}
	s.logFor(p.Name, task, "").WarnContext(ctx, "sched: parked PRs asked about", "question", text)
	return nil
}

// parkedQuestion builds the parked-PR question; its text recommends the act option, so that option is recommended.
func parkedQuestion(project string, task model.TaskID, text, act string) model.OwnerQuestion {
	return model.OwnerQuestion{ID: rand.Text(), TaskID: task, Project: project, Kind: model.QuestionParked, Cause: model.StopParked,
		Question:    text,
		Options:     []model.Option{{Label: act, Description: "see the question"}, {Label: parkedKeep, Description: "the project waits"}},
		Recommended: recommendAct}
}

// ownerParked returns the parked PRs only the owner unparks that have no open question of their own; a hold or a
// red outside the diff unparks without the owner.
func ownerParked(open []model.OpenPR, qs []model.OwnerQuestion) []model.OpenPR {
	var need []model.OpenPR
	for _, o := range open {
		if o.Class == model.ClassParked && o.Unpark == model.UnparkOwner &&
			!slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool { return q.TaskID == o.Task }) {
			need = append(need, o)
		}
	}
	return need
}

// ceilingText names each parked PR in need, which waits for the owner, with its reason.
func ceilingText(p config.Project, open, need []model.OpenPR) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project %s: %d PRs parked on you, the ceiling max_parked_prs is %d, so no new ordinary task starts. ",
		p.Name, countOwnerParked(open), p.MaxParkedPRs)
	for _, o := range need {
		fmt.Fprintf(&b, "PR %s is parked (%s) and waits for you. ", o.Label(), o.Reason)
	}
	fmt.Fprintf(&b, "Recommended: resolve PR %s.", need[0].Label())
	return b.String()
}

// ownerCapText names the cap, the count and each holder of a serial_parallel project that waits on the owner
// (SCENARIOS CH-113).
func ownerCapText(p config.Project, waiting []model.OpenPR) string {
	ids := make([]string, len(waiting))
	for i, o := range waiting {
		ids[i] = string(o.Task)
	}
	return fmt.Sprintf("Project %s: %d tasks wait for you (%s), the cap max_parked_prs is %d, so no new ordinary "+
		"task starts. Recommended: answer %s.", p.Name, len(waiting), strings.Join(ids, ", "), p.MaxParkedPRs, ids[0])
}

// fixParkText names the chain a parked fix-lane task blocks: the tasks paused until its fix merges.
func (s *Admission) fixParkText(ctx context.Context, p config.Project, fix model.Task) (string, error) {
	ids, err := s.d.Store.FixWaiters(ctx, fix.ID)
	if err != nil {
		return "", fmt.Errorf("sched: read the tasks waiting on fix %s: %w", fix.ID, err)
	}
	waiting := make([]string, len(ids))
	for i, id := range ids {
		waiting[i] = string(id)
	}
	chain := "no task waits on it yet"
	if len(waiting) > 0 {
		chain = "blocks " + strings.Join(waiting, ", ")
	}
	waits, err := s.parkedWait(ctx, p, fix)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Project %s: fix-lane task %s (%s) is %s and %s. %s The fix lane is stuck until you answer. "+
		"Recommended: unpark it.", p.Name, fix.ID, fix.Title, fix.State, chain, waits), nil
}

// countOwnerParked counts the parked PRs the owner unparks, the ones max_parked_prs counts (SCENARIOS CH-38).
func countOwnerParked(open []model.OpenPR) int {
	n := 0
	for _, o := range open {
		if o.Class == model.ClassParked && o.Unpark == model.UnparkOwner {
			n++
		}
	}
	return n
}
