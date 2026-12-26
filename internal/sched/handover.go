package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// ErrNoSkills is a verify-init run spawned without Deps.Skills; it fails closed (SCENARIOS VF-24).
var ErrNoSkills = errors.New("sched: no skill provisioner")

// Provisioner writes the named embedded skills beside a run's worktree and returns the directory to hand to the
// agent; skills.Provision is the real one.
type Provisioner interface {
	Provision(ctx context.Context, worktree string, names ...string) (string, error)
}

// LegacySkills removes the skill copies older fanin versions left in a worktree; skills.RemoveLegacy is the real one.
type LegacySkills interface {
	RemoveLegacy(ctx context.Context, log *slog.Logger, worktree string) error
}

// What a handover carries over from the task's earlier runs (spec: docs/dev/spec/handover.md).
const (
	// HandoverErrors is how many of the latest errors a handover lists.
	HandoverErrors = store.RunErrorsKept
	// HandoverTailLines is how many lines of the spent run's tail a handover keeps.
	HandoverTailLines = model.RunTailLines
	// HandoverAnswerMax is how many runes of a question, an answer or a note an answers line keeps.
	HandoverAnswerMax = 400
)

// RolledOverDetail leads the detail of a run that was replaced by a fresh one.
const RolledOverDetail = model.DetailRolledOver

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
	// answerLine and answerNote render an answered question and the note that came with its answer.
	answerLine = "%s → %s"
	answerNote = " (note: %s)"
	// shortSHA is how many characters of a head the PR section shows.
	shortSHA = 7
)

// savedNote is the open note of a spent run's work that fanind committed as hash and pushed to branch.
func savedNote(hash, branch string) string { return fmt.Sprintf(openSaved, hash, branch) }

// handOver replaces a spent run by a fresh run in the same slot that carries the handover in its prompt; once the
// task has used max_runs_per_task runs, the task moves to fallback instead and the worker stays open.
func (s *Scheduler) handOver(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState) error {
	return s.handOverAs(ctx, p, run, reason, why, fallback, false)
}

// handOverWith is handOver with opts; it waits while the host is not up (RH-31).
func (s *Scheduler) handOverWith(ctx context.Context, p config.Project, run model.Run, reason string,
	why model.RolloverReason, fallback model.TaskState, o handOpts) error {
	held, err := s.holdForHost(ctx, p, run, "handover", func(ctx context.Context, p config.Project) error {
		return s.handOverWith(ctx, p, run, reason, why, fallback, o)
	})
	if err != nil || held {
		return err
	}
	diag, triaged, err := s.capabilityTriage(ctx, run)
	if err != nil {
		return err
	}
	if triaged {
		reason = TriageLead + string(model.TriageCapability) + ": " + reason
		o.notes = append(slices.Clone(o.notes), fmt.Sprintf(TriageNote, diag))
	}
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if limit := p.Budgets.MaxRunsPerTask; len(runs) >= limit {
		prefix, attrs := BlockedDetail, model.Attrs(nil)
		if fallback == model.TaskPaused {
			prefix, attrs = PausedDetail, model.Attrs{model.AttrReason: string(why)}
		}
		_, err := s.toOwnerWith(ctx, p, run, fallback, model.StopBudget, attrs, fixedDetail(fmt.Sprintf("%s%s: %s; %s", prefix,
			run.Worker.Agent, reason, runsUsed(len(runs), limit))))
		return err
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
	p = OnTaskHost(p, task)
	ho, err := s.handover(ctx, run, reason)
	if err != nil {
		return err
	}
	tree, hasTree, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil {
		return err
	}
	if hasTree {
		ho.Worktree, ho.Branch = tree.Path, cmp.Or(ho.Branch, tree.Branch)
	}
	if o.upgrade {
		task = diagnosisTask(task)
	}
	ho.Open = append(ho.Open, o.notes...)
	if _, _, err := s.spec(ctx, p, task, run.Hint, "", ho.Markdown()); err != nil {
		return err
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	next := model.Run{TaskID: task.ID, Slot: run.Slot, Branch: run.Branch, Hint: run.Hint,
		Token: model.Token(rand.Text()), Budget: o.counts}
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
		next.ID, next.Number, next.Worker = RunID(task.ID, n), n, newWorker(hostName(p), AgentName(task.ID, n))
		if o.diagnosis {
			ev := model.Event{Type: model.EventWorkerNudged, Project: p.Name, TaskID: task.ID, RunID: run.ID,
				Detail: DiagnosisDetail, Attrs: model.Attrs{model.AttrKind: string(model.NudgeKindDiagnosis)}}
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		if err := tx.PlaceTask(ctx, task.ID, hostName(p)); err != nil {
			return err
		}
		return tx.CreateRun(ctx, next)
	})
	if err != nil {
		return fmt.Errorf("sched: hand run %s over: %w", run.ID, err)
	}
	s.d.Placer.Started(hostName(p), next.ID, s.d.Clock.Now())
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: run handed over", "agent", run.Worker.Agent, "next", next.Worker.Agent,
		"reason", reason)
	s.unwatch(run.ID)
	old := handle(p.Name, run)
	pr := reportedPROf(task, run)
	s.closing[run.ID] = true
	s.goCounted(ctx, log, func(ctx context.Context) {
		stopErr := s.d.Runtime.Stop(ctx, old)
		if stopErr != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "sched: cannot stop the spent worker; its pane stays open", "agent", old.Agent,
				"err", stopErr)
		}
		if hasTree {
			s.saveWork(ctx, p, run, tree.Path, &ho)
		}
		s.branchFacts(ctx, p, hasTree, pr, &ho)
		if o.failures && pr != 0 {
			ho.Failures = s.readCIDigest(ctx, p, run, pr).Render(digest.MaxBytes)
		}
		if o.diagnosis && hasTree {
			ho.Merge = s.mergeFacts(ctx, p, tree.Path)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.closing, run.ID)
			if stopErr == nil {
				if err := s.markClosed(ctx, run, nil); err != nil {
					log.WarnContext(ctx, "sched: cannot mark the spent worker closed", "err", err)
				}
			}
			s.launchHandedOver(ctx, p, task, next, ho)
		})
	})
	return nil
}

// handover gathers what run leaves its follow-up run from the facts of its task and of run (SCENARIOS RP-35).
func (s *Scheduler) handover(ctx context.Context, run model.Run, reason string) (prompt.Handover, error) {
	f, err := s.d.Store.DecisionFacts(ctx, run.TaskID)
	if err != nil {
		return prompt.Handover{}, fmt.Errorf("sched: read the facts of %s: %w", run.TaskID, err)
	}
	rf, err := s.d.Store.RunDecisionFacts(ctx, run.ID)
	if err != nil {
		return prompt.Handover{}, fmt.Errorf("sched: read the facts of %s: %w", run.ID, err)
	}
	answers, err := s.handoverAnswers(ctx, run.TaskID)
	if err != nil {
		return prompt.Handover{}, err
	}
	h := prompt.Handover{Answers: answers, FromRun: run.Number, Reason: reason, Branch: run.Branch, State: rf.Progress,
		Tail: lastLines(s.readTail(ctx, run), HandoverTailLines)}
	if f.FailedOutcome != "" {
		h.FailedStep = fmt.Sprintf(failedStep, f.FailedStep, f.FailedOutcome)
	}
	for _, e := range f.RunErrors {
		h.Errors = append(h.Errors, fmt.Sprintf("run %s: %s", e.Run, e.Detail))
	}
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

// handoverAnswers lists the answers to the worker questions of the task's runs, oldest first, with the note that
// came with each (SCENARIOS AW-70); an unreadable store fails the handover.
func (s *Scheduler) handoverAnswers(ctx context.Context, id model.TaskID) ([]string, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read the questions of %s: %w", id, err)
	}
	notes, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventOwnerNote)
	if err != nil {
		return nil, fmt.Errorf("sched: read the owner notes of %s: %w", id, err)
	}
	var out []string
	for _, q := range qs {
		if !workerQuestion(q.Kind) || q.AnsweredAt.IsZero() || q.AnsweredBy == model.AnsweredByFanin {
			continue
		}
		line := fmt.Sprintf(answerLine, cut(q.Question), cut(q.Answer))
		for _, n := range notes {
			if n.At.Equal(q.AnsweredAt) {
				line += fmt.Sprintf(answerNote, cut(n.Detail))
			}
		}
		out = append(out, line)
	}
	return out, nil
}

// workerQuestion reports whether kind is a question a worker asked, not one of fanind's own.
func workerQuestion(kind model.QuestionKind) bool {
	return slices.Contains([]model.QuestionKind{model.QuestionTranscript, model.QuestionDialog, model.QuestionTool,
		model.QuestionScope}, kind)
}

// cut puts text on one line and keeps at most HandoverAnswerMax runes of it.
func cut(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > HandoverAnswerMax {
		return string(r[:HandoverAnswerMax]) + "…"
	}
	return text
}

// launch writes the run's files and starts its worker in the background; a failure fails the run (SP-8). A
// start that needs what the reaper is removing waits for that removal (SCENARIOS SW-26).
func (s *Scheduler) launch(ctx context.Context, p config.Project, task model.Task, run model.Run, spec runtime.RunSpec) {
	spec.RunID, spec.Agent = run.ID, run.Worker.Agent
	if s.waitsForReaper(p, task, run, spec) {
		return
	}
	if err := s.register(ctx, p, run, spec); err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	env, err := s.maintainEnv(task, run)
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	paths, err := s.d.Files.Prepare(ctx, p, run, env)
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
	s.trackTemp(p, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		defer cancel()
		err := s.prepareTree(sctx, p, &spec)
		if err == nil {
			s.removeLegacySkills(sctx, log, spec)
			spec.SkillDir, err = s.provisionSkills(sctx, task, spec)
		}
		if err == nil {
			err = s.maintainSetup(sctx, p, task, spec)
		}
		if err == nil {
			spec.TempDir, err = s.makeTemp(sctx, p, spec)
		}
		if err != nil {
			s.post(ctx, func(ctx context.Context) { s.started(ctx, p, run, runtime.RunHandle{}, err) })
			return
		}
		begun := s.readStartHead(sctx, p, run, spec)
		h, err := s.d.Runtime.Start(sctx, spec)
		s.post(ctx, func(ctx context.Context) {
			s.heads.begun[run.ID] = begun
			s.started(ctx, p, run, h, err)
		})
	})
}

// verifySkills are the skills a task's labels call for: create (verify and formal) for verify-init, maintain for
// verify-maintain, none otherwise.
func verifySkills(task model.Task) []string {
	switch {
	case slices.Contains(task.Labels, model.LabelVerifyInit):
		return []string{skills.CreateVerify, skills.CreateFormalVerification}
	case slices.Contains(task.Labels, model.LabelVerifyMaintain):
		return []string{skills.MaintainVerify}
	}
	return nil
}

// provisionSkills writes the verify skill a task's labels call for beside its worktree and returns that directory, or
// "" when no skill is called for (SCENARIOS VF-24, VF-27).
func (s *Scheduler) provisionSkills(ctx context.Context, task model.Task, spec runtime.RunSpec) (string, error) {
	names := verifySkills(task)
	if len(names) == 0 {
		return "", nil
	}
	if s.d.Skills == nil {
		return "", fmt.Errorf("%w: task %s needs %v in %s; wire Deps.Skills", ErrNoSkills, task.ID, names, spec.Worktree)
	}
	dir, err := s.d.Skills.Provision(ctx, spec.Worktree, names...)
	if err != nil {
		return "", fmt.Errorf("sched: provision %v for task %s: %w", names, task.ID, err)
	}
	return dir, nil
}

// removeLegacySkills clears fanin's old in-worktree skill copies from a run's worktree; a failure is logged and the
// run starts anyway (SCENARIOS VF-58).
func (s *Scheduler) removeLegacySkills(ctx context.Context, log *slog.Logger, spec runtime.RunSpec) {
	if s.d.Legacy == nil || spec.Branch == "" {
		return
	}
	if err := s.d.Legacy.RemoveLegacy(ctx, log, spec.Worktree); err != nil {
		log.WarnContext(ctx, "sched: legacy skill cleanup failed; the run starts anyway", "worktree", spec.Worktree,
			"error", err)
	}
}

// releaseHeld frees a branch held by the worktree of another done, canceled or failed task of p; a live holder or no
// task's keeps heldErr (SCENARIOS SP-19).
func (s *Scheduler) releaseHeld(ctx context.Context, p config.Project, spec runtime.RunSpec,
	held *worktree.HeldError, heldErr error) (bool, error) {
	holder, err := s.holderOf(ctx, p, spec.TaskID, held.Holder)
	if err != nil {
		return false, err
	}
	switch {
	case holder.ID == "":
		return false, fmt.Errorf("%w: %w", errUnowned, heldErr)
	case holder.State != model.TaskDone && holder.State != model.TaskCanceled && holder.State != model.TaskFailed:
		return false, fmt.Errorf("%w; task %s (%s) still owns that worktree: finish, cancel or fail it first", heldErr,
			holder.ID, holder.State)
	}
	if err := s.d.Worktrees.Release(ctx, p, held.Holder, held.Branch); err != nil {
		return false, fmt.Errorf("sched: release worktree %s of %s task %s for branch %s: %w", held.Holder,
			holder.State, holder.ID, held.Branch, err)
	}
	s.logFor(p.Name, spec.TaskID, spec.RunID).InfoContext(ctx, "sched: released a finished task's worktree",
		"holder", holder.ID, "worktree", held.Holder, "branch", held.Branch)
	return true, nil
}

// holderOf is the task of p other than self on p's host with a run whose worktree is path; a zero task when none has.
func (s *Scheduler) holderOf(ctx context.Context, p config.Project, self model.TaskID, path string) (model.Task,
	error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return model.Task{}, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.ID == self || hostName(OnTaskHost(p, t)) != hostName(p) {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return model.Task{}, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		for _, run := range runs {
			if tree, ok, err := s.treeFor(ctx, p, t, run.Hint); err != nil {
				return model.Task{}, err
			} else if ok && filepath.Clean(tree.Path) == filepath.Clean(path) {
				return t, nil
			}
		}
	}
	return model.Task{}, nil
}
