package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// errStackMoved is a predecessor that left its gate between the pick and the spawn; the next step picks again.
var errStackMoved = errors.New("sched: the predecessor of a stacked start moved on")

// predecessorOpen are the states of a predecessor a stacked task may continue beside.
var predecessorOpen = []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating, model.TaskNeedsOwner,
	model.TaskPaused}

// stackWork is the scheduler's stack reader; nil when the branch work has none, and then nothing stacks.
func (d *Deps) stackWork() StackWork {
	w, _ := d.Branches.(StackWork)
	return w
}

// stackPicks are the queued tasks that may start on another task's PR branch, with that task.
type stackPicks struct {
	tasks []model.Task
	on    map[model.TaskID]model.TaskID
}

// stackReady returns the tasks of p that may start stacked: the continuation of an active stack whose predecessor is
// still open, or with chain.stack a fresh one on a gating predecessor (SCENARIOS CH-78, CH-79, CH-88).
func (s *Admission) stackReady(ctx context.Context, p config.Project) (stackPicks, error) {
	picks := stackPicks{on: map[model.TaskID]model.TaskID{}}
	active, err := s.d.Store.ActiveStacks(ctx, p.Name)
	if err != nil {
		return picks, fmt.Errorf("sched: %w", err)
	}
	if len(active) == 0 && !p.Chain.Stack {
		return picks, nil
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return picks, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.State != model.TaskQueued || t.DuplicateOf != "" {
			continue
		}
		st, ok, err := s.stackOf(ctx, p, t, active)
		if err != nil {
			return picks, err
		}
		if ok {
			picks.tasks, picks.on[t.ID] = append(picks.tasks, t), st.On
		}
	}
	return picks, nil
}

// stackOf is the stack relation queued task t may start with now; ok is false when it may not start stacked.
func (s *Admission) stackOf(ctx context.Context, p config.Project, t model.Task, active []model.RunStack) (model.RunStack,
	bool, error) {
	if i := slices.IndexFunc(active, func(r model.RunStack) bool { return r.TaskID == t.ID }); i >= 0 {
		on, err := s.d.Store.Task(ctx, active[i].On)
		if err != nil {
			return model.RunStack{}, false, fmt.Errorf("sched: read the predecessor of %s: %w", t.ID, err)
		}
		return active[i], slices.Contains(predecessorOpen, on.State), nil
	}
	if !p.Chain.Stack || len(active) > 0 || !s.stackable(p, t) {
		return model.RunStack{}, false, nil
	}
	on, ok, err := s.d.Store.OnlyOpenAfter(ctx, t)
	if err != nil || !ok || on.Project != p.Name || on.State != model.TaskGating || on.Shape != model.ShapePR {
		return model.RunStack{}, false, err
	}
	return s.freshStack(ctx, p, t, on)
}

// stackable reports whether t is a task that starts a new branch of its own with a Claude worker.
func (s *Admission) stackable(p config.Project, t model.Task) bool {
	kind := t.WorkerKind
	if kind == "" {
		kind = p.WorkerKind
	}
	return s.d.stackWork() != nil && kind != intake.KindOpencode &&
		t.Shape == model.ShapePR && !t.FixLane && t.Branch == "" && t.PR == 0
}

// freshStack is the relation t starts with on the gating task on, whose PR head the gate has read.
func (s *Admission) freshStack(ctx context.Context, p config.Project, t, on model.Task) (model.RunStack, bool, error) {
	runs, err := s.d.Store.RunsOf(ctx, []model.TaskID{t.ID, on.ID})
	if err != nil {
		return model.RunStack{}, false, fmt.Errorf("sched: read the runs of %s and %s: %w", t.ID, on.ID, err)
	}
	pr, ok := model.HeldPR(on, runs[on.ID])
	if len(runs[t.ID]) > 0 || !ok || pr.PR == 0 || pr.Branch == "" {
		return model.RunStack{}, false, nil
	}
	rec, ok, err := s.d.Store.GateRecord(ctx, on.ID)
	if err != nil {
		return model.RunStack{}, false, fmt.Errorf("sched: read the PR head of %s: %w", on.ID, err)
	}
	if !ok || rec.Reading.Head == "" {
		return model.RunStack{}, false, nil
	}
	return model.RunStack{TaskID: t.ID, Project: p.Name, On: on.ID, Branch: pr.Branch, PR: pr.PR,
		Synced: rec.Reading.Head, Head: rec.Reading.Head}, true, nil
}

// stackStart is stackOf for a task about to spawn; refused is true for one that lost its predecessor's gate since it
// was picked and whose after tasks are still open.
func (s *Admission) stackStart(ctx context.Context, p config.Project, t model.Task) (st model.RunStack, refused bool,
	err error) {
	if len(t.After) == 0 {
		return st, false, nil
	}
	active, err := s.d.Store.ActiveStacks(ctx, p.Name)
	if err != nil {
		return st, false, fmt.Errorf("sched: %w", err)
	}
	st, ok, err := s.stackOf(ctx, p, t, active)
	if err != nil || ok {
		return st, false, err
	}
	free, err := s.d.Store.AfterFree(ctx, t)
	return model.RunStack{}, !free, err
}

// writeStack records the relation st of the fresh run; a predecessor that left its gate is errStackMoved. A follow-up
// run takes the relation of the run before it.
func writeStack(ctx context.Context, tx *store.Tx, run model.Run, st model.RunStack) error {
	if st.On == "" || st.RunID != "" {
		return tx.CarryStack(ctx, run)
	}
	on, err := tx.Task(ctx, st.On)
	if err != nil {
		return err
	}
	if on.State != model.TaskGating {
		return fmt.Errorf("%w: %s is %s", errStackMoved, on.ID, on.State)
	}
	st.RunID = run.ID
	if err := tx.SetRunStack(ctx, st); err != nil {
		return err
	}
	return stackEvent(ctx, tx, st, model.StackStarted, "")
}

// stackEvent records a step of the relation st; note goes to the task's next run, if it is set.
func stackEvent(ctx context.Context, tx *store.Tx, st model.RunStack, step model.StackStep, note string) error {
	attrs := model.Attrs{model.AttrKind: string(step), model.AttrHead: st.Synced}
	if note != "" {
		attrs[model.AttrNote] = note
	}
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventStackChanged, Project: st.Project, TaskID: st.TaskID,
		RunID: st.RunID, Detail: string(step) + ": " + st.Text(), Attrs: attrs})
	return err
}

// stackUnlanded reports whether t is queued with an active stack whose predecessor has merged: its branch is brought
// onto the base before its next run starts (SCENARIOS CH-85).
func (s *Admission) stackUnlanded(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	if len(t.After) == 0 {
		return false, nil
	}
	active, err := s.d.Store.ActiveStacks(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("sched: %w", err)
	}
	i := slices.IndexFunc(active, func(r model.RunStack) bool { return r.TaskID == t.ID })
	if i < 0 {
		return false, nil
	}
	on, err := s.d.Store.Task(ctx, active[i].On)
	if err != nil {
		return false, fmt.Errorf("sched: read the predecessor of %s: %w", t.ID, err)
	}
	return !slices.Contains(predecessorOpen, on.State), nil
}

// stackSpec puts run's active stack into its spec: the head its new worktree branches from (SCENARIOS CH-78).
func (s *Scheduler) stackSpec(ctx context.Context, run model.Run, spec *runtime.RunSpec) (model.RunStack, error) {
	st, ok, err := s.d.Store.RunStack(ctx, run.ID)
	if err != nil {
		return st, fmt.Errorf("sched: %w", err)
	}
	if !ok || st.Ended != "" {
		return model.RunStack{}, nil
	}
	spec.From, spec.FromBranch = st.Synced, st.Branch
	return st, nil
}

// stackPrompt appends the rules of a stacked run to its prompt once its worktree is there; unreadable files are
// logged and named as such.
func (s *Scheduler) stackPrompt(ctx context.Context, p config.Project, st model.RunStack, spec *runtime.RunSpec) {
	if st.On == "" {
		return
	}
	var files []string
	err := errNoStackWork
	if w := s.d.stackWork(); w != nil {
		files, err = w.StackFiles(ctx, p, spec.Worktree, st.Synced)
	}
	if err != nil {
		s.logFor(p.Name, st.TaskID, st.RunID).WarnContext(ctx, "sched: cannot read the files of the predecessor's PR",
			"on", st.On, "err", err)
	}
	spec.Prompt += "\n" + stackSection(st, p.Base, files)
}

// errNoStackWork is a scheduler whose branch work reads no stacks.
var errNoStackWork = errors.New("sched: no stack work configured")

// markStacks sets StackOn on the holders whose newest run is stacked.
func (s *Admission) markStacks(ctx context.Context, p config.Project, open []model.OpenPR) ([]model.OpenPR, error) {
	active, err := s.d.Store.ActiveStacks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: %w", err)
	}
	for i, o := range open {
		if j := slices.IndexFunc(active, func(r model.RunStack) bool { return r.TaskID == o.Task }); j >= 0 {
			open[i].StackOn = active[j].On
		}
	}
	return open, nil
}

// withoutPredecessor drops the holder task may start stacked on; the others hold it by the normal rule.
func (s *Admission) withoutPredecessor(ctx context.Context, p config.Project, task model.Task,
	open []model.OpenPR) ([]model.OpenPR, error) {
	stack, _, err := s.stackStart(ctx, p, task)
	if err != nil {
		return nil, err
	}
	return model.WithoutHolder(open, stack.On), nil
}
