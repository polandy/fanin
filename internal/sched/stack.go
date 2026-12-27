package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// errStackMoved is a predecessor that left its gate between the pick and the spawn; the next step picks again.
var errStackMoved = errors.New("sched: the predecessor of a stacked start moved on")

// errNoStackWork is a scheduler whose branch work lists no stacked files.
var errNoStackWork = errors.New("sched: no stack work configured")

// predecessorOpen are the states of a predecessor a stacked task may continue beside.
var predecessorOpen = []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating, model.TaskNeedsOwner,
	model.TaskPaused}

// StackWork is an optional part of Deps.Branches; without it nothing stacks (SCENARIOS CH-118).
type StackWork interface {
	// StackFiles lists the files head changes against the project's base.
	StackFiles(ctx context.Context, p config.Project, tree, head string) ([]string, error)
}

// StackFiles lists the files head changes against origin's base.
func (g GitBranchWork) StackFiles(ctx context.Context, p config.Project, tree, head string) ([]string, error) {
	out, err := g.git(ctx, tree, "diff", "--name-only", "--no-renames", "origin/"+p.Base+"..."+head, "--")
	return lines(out), err
}

// lines are the non-empty lines of out.
func lines(out string) []string {
	var l []string
	for _, s := range strings.Split(out, "\n") {
		if s = strings.TrimSpace(s); s != "" {
			l = append(l, s)
		}
	}
	return l
}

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

// withStacks adds the tasks that may start stacked to ready and names the predecessor of each.
func (s *Admission) withStacks(ctx context.Context, p config.Project,
	ready []model.Task) ([]model.Task, map[model.TaskID]model.TaskID, error) {
	picks, err := s.stackReady(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	picks.tasks = slices.DeleteFunc(picks.tasks, func(t model.Task) bool {
		_, picking := s.picking[t.ID]
		return picking || s.passed[t.ID] || s.host.quotaSkips(t.ID) || s.host.freshHeld(t.ID)
	})
	return append(ready, picks.tasks...), picks.on, nil
}

// stackReady returns the tasks of p that may start stacked: the continuation of an active stack whose predecessor is
// still open, or with chain.stack a fresh one on a gating predecessor (SCENARIOS CH-118, CH-119).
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
func (s *Admission) stackOf(ctx context.Context, p config.Project, t model.Task,
	active []model.RunStack) (model.RunStack, bool, error) {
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

// stackable reports whether t starts a new branch of its own with a Claude worker in a project on this host.
func (s *Admission) stackable(p config.Project, t model.Task) bool {
	kind := t.WorkerKind
	if kind == "" {
		kind = p.WorkerKind
	}
	return s.d.stackWork() != nil && !isRemote(p) && kind != intake.KindOpencode &&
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

// stackFor is the relation task t spawns with; refused is true for a task that lost its predecessor's gate since it was
// picked and whose after tasks are still open. A task without a relation gets the zero one.
func (s *Admission) stackFor(ctx context.Context, p config.Project, t model.Task) (st model.RunStack, refused bool,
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

// stackStart is stackFor for a task about to spawn; ok is false when it must not start now.
func (s *Admission) stackStart(ctx context.Context, p config.Project, t model.Task) (model.RunStack, bool, error) {
	st, refused, err := s.stackFor(ctx, p, t)
	if refused {
		s.logFor(p.Name, t.ID, "").InfoContext(ctx, "sched: not started, its after task moved on since the pick")
	}
	return st, !refused && err == nil, err
}

// withoutPredecessor drops the holder task may start stacked on; the others hold it by the normal rule.
func (s *Admission) withoutPredecessor(ctx context.Context, p config.Project, task model.Task,
	open []model.OpenPR) ([]model.OpenPR, error) {
	stack, _, err := s.stackFor(ctx, p, task)
	if err != nil {
		return nil, err
	}
	return model.WithoutHolder(open, stack.On), nil
}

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
	attrs := model.Attrs{model.AttrKind: string(model.StackStarted), model.AttrHead: st.Synced}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventStackChanged, Project: st.Project, TaskID: st.TaskID,
		RunID: st.RunID, Detail: string(model.StackStarted) + ": " + st.Text(), Attrs: attrs})
	return err
}

// stackMoved reports whether err is a predecessor that moved on; the start is dropped and picked again.
func stackMoved(ctx context.Context, log *slog.Logger, err error) bool {
	if !errors.Is(err, errStackMoved) {
		return false
	}
	log.InfoContext(ctx, "sched: not started", "err", err)
	return true
}

// createStackedRun writes a follow-up run and hands the relation of the run before it on.
func createStackedRun(ctx context.Context, tx *store.Tx, next model.Run) error {
	if err := tx.CreateRun(ctx, next); err != nil {
		return err
	}
	return tx.CarryStack(ctx, next)
}

// prepareStacked is prepareTree for a run that may be stacked: its worktree starts at the synced head of the
// predecessor's branch, and its prompt ends with the stack rules (SCENARIOS CH-118).
func (s *Scheduler) prepareStacked(ctx context.Context, p config.Project, run model.Run, spec *runtime.RunSpec) error {
	if !p.Chain.Stack {
		return s.prepareTree(ctx, p, spec)
	}
	st, ok, err := s.d.Store.RunStack(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	stacked := ok && st.Ended == "" && st.On != ""
	if stacked {
		spec.From, spec.FromBranch = st.Synced, st.Branch
	}
	if err := s.prepareTree(ctx, p, spec); err != nil || !stacked {
		return err
	}
	var files []string
	err = errNoStackWork
	if w := s.d.stackWork(); w != nil {
		files, err = w.StackFiles(ctx, p, spec.Worktree, st.Synced)
	}
	if err != nil {
		s.logFor(p.Name, st.TaskID, st.RunID).WarnContext(ctx, "sched: cannot read the files of the predecessor's PR",
			"on", st.On, "err", err)
	}
	spec.Prompt += "\n" + stackSection(st, p.Base, files)
	return nil
}

// stackSection are the rules of a stacked run its prompt ends with (SCENARIOS CH-118).
func stackSection(st model.RunStack, base string, files []string) string {
	touched := "fanin could not read the files it changes; list them with `git diff --name-only origin/" + base +
		"..." + st.Synced + "`."
	if len(files) > 0 {
		touched = "the files it changes:\n- `" + strings.Join(files, "`\n- `") + "`"
	}
	return fmt.Sprintf(`## Stacked on another task's open PR

Your branch does not start at %[1]s: it builds on task %[2]s, whose PR #%[3]d (branch %[4]s, head %[5]s) is still in
review; %[6]s

- You may change these files where your own work needs it. Never revert or rework that task's change, and never push to
  its branch.
- To take over newer commits of that branch, merge it into yours: %[7]s.
- Open no PR, whatever the rules above say: push your branch and report %[8]s with it.
`, "`"+base+"`", st.On, st.PR, "`"+st.Branch+"`", "`"+model.ShortHead(st.Synced)+"`", touched,
		"`git fetch origin "+st.Branch+" && git merge origin/"+st.Branch+"`", "`pushed`")
}

// writeRunStacked is writeRun followed by the relation the run starts with.
func writeRunStacked(ctx context.Context, tx *store.Tx, task model.Task, host string, slot int, hint, branch string,
	choice config.ModelChoice, mode model.PermissionMode, st model.RunStack) (model.Run, error) {
	run, err := writeRun(ctx, tx, task, host, slot, hint, branch, choice, mode)
	if err != nil {
		return model.Run{}, err
	}
	return run, writeStack(ctx, tx, run, st)
}
