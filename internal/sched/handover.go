package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/worktree"
)

// ErrNoSkills is a verify-init run spawned without Deps.Skills; it fails closed (SCENARIOS VF-24).
var ErrNoSkills = errors.New("sched: no skill provisioner")

// Provisioner writes the named embedded skills into a run's worktree; skills.Provision is the real one.
type Provisioner interface {
	Provision(ctx context.Context, worktree string, names ...string) error
}

// What a handover carries over from the task's earlier runs (spec: docs/dev/spec/handover.md).
const (
	// HandoverErrors is how many of the latest errors a handover lists.
	HandoverErrors = 5
	// HandoverTailLines is how many lines of the spent run's tail a handover keeps.
	HandoverTailLines = 40
)

// RolledOverDetail leads the detail of a run that was replaced by a fresh one.
const RolledOverDetail = "rolled over: "

// The notes a handover lists as open.
const (
	openPR       = "PR #%d is open; carry it on instead of opening a new one."
	openBlocked  = "The run was blocked: %s"
	openUnpushed = "The run was asked to push its commits and did not report; check for unpushed commits first."
	openSaved    = "fanind committed the uncommitted work as `%s` and pushed `%s`."
	openUnsaved  = "fanind could not save the work: %v; it stays uncommitted in the worktree."
	// unreadFact fills a section whose fact could not be read; the handover goes on without it.
	unreadFact = "Unreadable: %v"
	// wipMessage is the commit message of a spent run's saved work.
	wipMessage = "chore(wip): save the work of run %d at its handover"
	// prLine and checkLine render the task's PR and each of its checks.
	prLine    = "PR #%d: %s, head %s"
	checkLine = "%s: %s"
	// failedStep renders the verify step that failed last.
	failedStep = "verify step `%s`: %s"
	// shortSHA is how many characters of a head the PR section shows.
	shortSHA = 7
)

// savedNote is the open note of a spent run's work that fanind committed as hash and pushed to branch.
func savedNote(hash, branch string) string { return fmt.Sprintf(openSaved, hash, branch) }

// errorDetails lead the run_state details a handover lists as errors.
var errorDetails = []string{StalledDetail, SpawnFailedDetail, TimeoutDetail, RolledOverDetail, NudgeFailedDetail}

// handOver replaces a spent run by a fresh run in the same slot that carries the handover in its prompt; once the
// task has used max_runs_per_task runs, the task moves to fallback instead and the worker stays open.
func (s *Scheduler) handOver(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState) error {
	return s.handOverAs(ctx, p, run, reason, why, fallback, false)
}

// handOverAs is handOver; a diagnosis run starts on the upgrade model and records its single use (AW-39).
func (s *Scheduler) handOverAs(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState, diagnosis bool) error {
	var o handOpts
	if diagnosis {
		o = handOpts{diagnosis: true, upgrade: true, notes: []string{DiagnosisNote}}
	}
	return s.handOverWith(ctx, p, run, reason, why, fallback, o)
}

// handOpts shape a handover: the fresh run may start on the upgrade model, carry notes as open items, and a
// diagnosis run records its single use.
type handOpts struct {
	diagnosis bool
	upgrade   bool
	notes     []string
}

// handOverWith is handOver with opts.
func (s *Scheduler) handOverWith(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState, o handOpts) error {
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if limit := p.Budgets.MaxRunsPerTask; len(runs) >= limit {
		prefix := BlockedDetail
		if fallback == model.TaskPaused {
			prefix = PausedDetail
		}
		return s.toOwner(ctx, p, run, fallback, fmt.Sprintf("%s%s: %s; %d of %d runs used", prefix,
			run.Worker.Agent, reason, len(runs), limit))
	}
	if lead, ok, err := s.runaway(ctx, run.TaskID); err != nil || ok {
		if err != nil {
			return err
		}
		return s.parkRunaway(ctx, p, run, lead)
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	ho, err := s.handover(ctx, run, reason)
	if err != nil {
		return err
	}
	tree, hasTree := treeOf(p, task, run.Hint)
	if hasTree {
		ho.Worktree, ho.Branch = tree.Path, cmp.Or(ho.Branch, tree.Branch)
	}
	if o.upgrade {
		task = diagnosisTask(task)
	}
	ho.Open = append(ho.Open, o.notes...)
	if _, _, err := s.spec(p, task, run.Hint, "", ho.Markdown()); err != nil {
		return err
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	next := model.Run{TaskID: task.ID, Slot: run.Slot, Branch: run.Branch, Hint: run.Hint,
		Token: model.Token(rand.Text())}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunStateAttrs(ctx, run.ID, model.RunRolledOver, RolledOverDetail+reason,
			model.Attrs{model.AttrReason: string(why)}); err != nil {
			return err
		}
		cur, err := tx.Task(ctx, task.ID)
		if err != nil {
			return err
		}
		if cur.State == model.TaskGating {
			if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, RolledOverDetail+reason); err != nil {
				return err
			}
		}
		if err := disarm(ctx, tx, timers); err != nil {
			return err
		}
		n, err := nextRunNumber(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		next.ID, next.Number, next.Worker = RunID(task.ID, n), n, model.Worker{Agent: AgentName(task.ID, n)}
		if o.diagnosis {
			ev := model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: task.ID, RunID: run.ID,
				Detail: DiagnosisDetail, Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindDiagnosis)}}
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return tx.CreateRun(ctx, next)
	})
	if err != nil {
		return fmt.Errorf("sched: hand run %s over: %w", run.ID, err)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: run handed over", "agent", run.Worker.Agent, "next", next.Worker.Agent,
		"reason", reason)
	s.unwatch(run.ID)
	old := handle(p.Name, run)
	pr := task.PR
	if res := run.Result; pr == 0 && res != nil && res.Kind == model.ResultDonePR {
		pr = res.PR
	}
	safego.Go(ctx, log, func(ctx context.Context) {
		if err := s.d.Runtime.Stop(ctx, old); err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "sched: cannot stop the spent worker; its pane stays open", "agent", old.Agent,
				"err", err)
		}
		if hasTree {
			s.saveWork(ctx, p, run, tree.Path, &ho)
		}
		s.branchFacts(ctx, p, hasTree, pr, &ho)
		s.post(ctx, func(ctx context.Context) { s.launchHandedOver(ctx, p, task, next, ho) })
	})
	return nil
}

// handover gathers what run leaves its follow-up run.
func (s *Scheduler) handover(ctx context.Context, run model.Run, reason string) (prompt.Handover, error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return prompt.Handover{}, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	h := prompt.Handover{FromRun: run.Number, Reason: reason, Branch: run.Branch,
		Tail: lastLines(run.Tail, HandoverTailLines)}
	var step string
	for _, ev := range evs {
		note, isVerify := strings.CutPrefix(ev.Detail, verify.ProgressPrefix)
		switch {
		case ev.Type == model.EventProgress && isVerify:
			step, h.FailedStep = verifyStep(note, step, h.FailedStep)
			if ev.RunID == run.ID {
				h.State = ev.Detail
			}
		case ev.RunID == run.ID && ev.Type == model.EventProgress:
			h.State = ev.Detail
		case ev.Type == model.EventRunState && hasAnyPrefix(ev.Detail, errorDetails):
			h.Errors = append(h.Errors, fmt.Sprintf("run %s: %s", ev.RunID, ev.Detail))
		}
	}
	h.Errors = h.Errors[max(0, len(h.Errors)-HandoverErrors):]
	if res := run.Result; res != nil {
		if h.State == "" {
			h.State = fmt.Sprintf("Last report: %s %s", res.Kind, res.Text)
		}
		switch {
		case res.Kind == model.ResultDonePR && res.PR > 0:
			h.Open = append(h.Open, fmt.Sprintf(openPR, res.PR))
		case res.Kind == model.ResultBlocked:
			h.Open = append(h.Open, fmt.Sprintf(openBlocked, res.Text))
		}
	}
	if run.Budget.SecureNudges > 0 {
		h.Open = append(h.Open, openUnpushed)
	}
	return h, nil
}

// launch writes the run's files and starts its worker in the background; a failure fails the run (SP-8).
func (s *Scheduler) launch(ctx context.Context, p config.Project, task model.Task, run model.Run, spec runtime.RunSpec) {
	spec.RunID, spec.Agent = run.ID, run.Worker.Agent
	paths, err := s.d.Files.Prepare(ctx, p, run)
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	spec.MCPConfig, spec.Settings, spec.OpencodeConfig = paths.MCPConfig, paths.Settings, paths.OpencodeConfig
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: spawning", "agent", spec.Agent, "slot", run.Slot, "model", spec.Model,
		"worktree", spec.Worktree)
	sctx, cancel := context.WithCancel(ctx)
	s.spawning[run.ID] = cancel
	safego.Go(ctx, log, func(ctx context.Context) {
		defer cancel()
		err := s.prepareTree(sctx, p, spec)
		if err == nil {
			err = s.provisionSkills(sctx, task, spec)
		}
		if err != nil {
			s.post(ctx, func(ctx context.Context) { s.started(ctx, p, run, runtime.RunHandle{}, err) })
			return
		}
		h, err := s.d.Runtime.Start(sctx, spec)
		s.post(ctx, func(ctx context.Context) { s.started(ctx, p, run, h, err) })
	})
}

// verifySkill is the skill a task's labels call for: create for verify-init, maintain for verify-maintain, "" for none.
func verifySkill(task model.Task) string {
	switch {
	case slices.Contains(task.Labels, model.LabelVerifyInit):
		return skills.CreateVerify
	case slices.Contains(task.Labels, model.LabelVerifyMaintain):
		return skills.MaintainVerify
	}
	return ""
}

// provisionSkills puts the verify skill a task's labels call for into its worktree (SCENARIOS VF-24, VF-27).
func (s *Scheduler) provisionSkills(ctx context.Context, task model.Task, spec runtime.RunSpec) error {
	name := verifySkill(task)
	if name == "" {
		return nil
	}
	if s.d.Skills == nil {
		return fmt.Errorf("%w: task %s needs %s in %s; wire Deps.Skills", ErrNoSkills, task.ID, name, spec.Worktree)
	}
	if err := s.d.Skills.Provision(ctx, spec.Worktree, name); err != nil {
		return fmt.Errorf("sched: provision %s for task %s: %w", name, task.ID, err)
	}
	return nil
}

// prepareTree creates or reuses the worktree of a spec with a branch (SCENARIOS SP-12).
func (s *Scheduler) prepareTree(ctx context.Context, p config.Project, spec runtime.RunSpec) error {
	if spec.Branch == "" {
		return nil
	}
	if s.d.Worktrees == nil {
		return fmt.Errorf("%w: %s on %s for project %s; wire Deps.Worktrees", ErrNoWorktrees, spec.Worktree,
			spec.Branch, p.Name)
	}
	tree := worktree.Tree{Path: spec.Worktree, Branch: spec.Branch, Adopt: spec.Adopt}
	err := s.d.Worktrees.Prepare(ctx, p, tree)
	var held *worktree.HeldError
	if errors.As(err, &held) {
		var released bool
		if released, err = s.releaseHeld(ctx, p, spec, held, err); released {
			err = s.d.Worktrees.Prepare(ctx, p, tree)
		}
	}
	if err != nil {
		return fmt.Errorf("sched: prepare worktree %s on %s: %w", spec.Worktree, spec.Branch, err)
	}
	return nil
}

// releaseHeld frees a branch held by the worktree of another done or canceled task of p; a holder that is live,
// failed (it may be requeued) or no task's keeps heldErr (SCENARIOS SP-19).
func (s *Scheduler) releaseHeld(ctx context.Context, p config.Project, spec runtime.RunSpec,
	held *worktree.HeldError, heldErr error) (bool, error) {
	holder, err := s.holderOf(ctx, p, spec.TaskID, held.Holder)
	if err != nil {
		return false, err
	}
	if holder.ID == "" || (holder.State != model.TaskDone && holder.State != model.TaskCanceled) {
		return false, heldErr
	}
	if err := s.d.Worktrees.Release(ctx, p, held.Holder, held.Branch); err != nil {
		return false, fmt.Errorf("sched: release worktree %s of %s task %s for branch %s: %w", held.Holder,
			holder.State, holder.ID, held.Branch, err)
	}
	s.logFor(p.Name, spec.TaskID, spec.RunID).InfoContext(ctx, "sched: released a finished task's worktree",
		"holder", holder.ID, "worktree", held.Holder, "branch", held.Branch)
	return true, nil
}

// holderOf is the task of p other than self with a run whose worktree is path; a zero task when none has.
func (s *Scheduler) holderOf(ctx context.Context, p config.Project, self model.TaskID, path string) (model.Task,
	error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return model.Task{}, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.ID == self {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return model.Task{}, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		for _, run := range runs {
			if tree, ok := WorktreeOf(p, t, run.Hint); ok && filepath.Clean(tree) == filepath.Clean(path) {
				return t, nil
			}
		}
	}
	return model.Task{}, nil
}

// handle is the runtime handle of the run's stored worker.
func handle(project string, run model.Run) runtime.RunHandle {
	return runtime.RunHandle{TaskID: run.TaskID, RunID: run.ID, Project: project, Host: run.Worker.Host,
		Agent: run.Worker.Agent, Workspace: run.Worker.Workspace, Tab: run.Worker.Tab, Pane: run.Worker.Pane,
		Runtime: run.Worker.Runtime}
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// ResumedReason is the handover reason of a queued task with earlier runs that no resume names (SCENARIOS OA-11).
const ResumedReason = "resumed"

// continued is the continuation of a queued task with earlier runs: its last run and that run's handover.
type continued struct {
	ok       bool
	last     model.Run
	handover prompt.Handover
}

// continuation reads whether a queued task continues its last run; the reason is the latest task_resumed detail.
func (s *Scheduler) continuation(ctx context.Context, p config.Project, task model.Task) (continued, error) {
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil || len(runs) == 0 || task.Shape == model.ShapePlan {
		if err != nil {
			err = fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
		}
		return continued{}, err
	}
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return continued{}, fmt.Errorf("sched: read the events of %s: %w", task.ID, err)
	}
	reason := ResumedReason
	for _, ev := range evs {
		if ev.Type == model.EventTaskResumed {
			reason = cmp.Or(ev.Detail, ResumedReason)
		}
	}
	last := runs[len(runs)-1]
	ho, err := s.handover(ctx, last, reason)
	if err != nil {
		return continued{}, err
	}
	s.logFor(p.Name, task.ID, last.ID).InfoContext(ctx, "sched: continuing the last run", "reason", reason)
	return continued{ok: true, last: last, handover: ho}, nil
}
