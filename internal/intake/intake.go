// Package intake turns every task source into one TaskRequest and queues it in the store (concept: Intake;
// spec in docs/dev/spec/intake.md).
package intake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// KindOpencode is the name of the worker kind that runs in the opencode sandbox (see SCENARIOS SP-9).
const KindOpencode = "opencode"

// The intake errors; the API maps them to status codes.
var (
	// ErrInvalid is a request that breaks a rule; nothing was queued.
	ErrInvalid = errors.New("intake: invalid task request")
	// ErrUnknownProject is a project the config does not name.
	ErrUnknownProject = errors.New("intake: unknown project")
	// ErrExists is a request whose task ID is already queued.
	ErrExists = errors.New("intake: task exists")
)

// TaskRequest is what every source (CLI, chain file, webhook) asks for.
type TaskRequest struct {
	// ID names the task; empty takes the next "<project>-<n>".
	ID      model.TaskID
	Project string
	// Task is an owner task (shape pr), Analyze an owner question (shape analysis) and Plan a goal or plan to plan
	// (shape plan, SCENARIOS PL-1). Exactly one is set.
	Task    string
	Analyze string
	Plan    string
	// Model and Worker override the project's model and worker kind.
	Model  string
	Worker string
	// After lists the tasks that must be done first.
	After []model.TaskID
	// AfterVerified lists the tasks of After whose edge also needs a passed post-merge hook (SCENARIOS CH-64).
	AfterVerified []model.TaskID
	// AfterStarted lists the tasks of After that only have to start (SCENARIOS CH-95).
	AfterStarted []model.TaskID
	// AllowedPaths is the task's file scope; see scope.Validate for its rules (SCENARIOS SC-1).
	AllowedPaths []string
	// Lane is the owner's lane in a serial_parallel lanes project; empty derives it from AllowedPaths (CH-65).
	Lane string
	// Branch is a pushed branch the task continues instead of a new one and PR its open PR; PR needs Branch
	// (SCENARIOS SP-17).
	Branch string
	PR     int
	// Priority ranks the task for dispatch; empty means high with a PR, else normal (SCENARIOS CH-6, CH-7).
	Priority model.Priority
	// Labels and Upgrade feed the project's model rules (SCENARIOS MC-1).
	Labels  []string
	Upgrade bool
	// FixFor names the task, PR number or hold ID this task fixes; the task joins the fix lane (SCENARIOS CH-8).
	FixFor string
	// FoundBy names who found the defect the task fixes; it needs no FixFor (SCENARIOS SF-100).
	FoundBy model.FoundBy
	// Force joins the fix lane with FixFor although an open lane task fixes the same cause (SCENARIOS CH-39).
	Force bool
	// Backlog files the task as an idea in the backlog: the scheduler never picks it until the owner promotes it.
	Backlog bool
	// Replaces names a failed or canceled task the new task supersedes (SCENARIOS OA-49).
	Replaces string
	// Milestone names the milestone the task joins and Size its size class (SCENARIOS MS-4, MS-12).
	Milestone model.MilestoneID
	Size      model.Size
	// Check runs the thin-task checks of the project's intake block; the owner sources set it (SCENARIOS IN-14).
	Check bool
	// AcceptWarnings queues a checked task despite its findings; intake.strict still refuses (SCENARIOS IN-26).
	AcceptWarnings bool
	// tree is the project's tracked files as Service read them for the path check.
	tree *repoTree
}

// Service queues requests in the store, checked against the config.
type Service struct {
	cfg config.Source
	st  *store.Store
	// tracked lists a project's tracked files for the bracket check of allowed_paths; nil skips the check.
	tracked TrackedFiles
}

// TrackedFiles lists the files git tracks in p's checkout, repo-relative.
type TrackedFiles func(ctx context.Context, p config.Project) ([]string, error)

// WithTracked sets the lister behind the bracket check of allowed_paths (SCENARIOS SC-13) and returns s.
func (s *Service) WithTracked(f TrackedFiles) *Service {
	s.tracked = f
	return s
}

// New returns a Service over st that validates against cfg's current config on every call; a Config value is a
// fixed one, a *config.Live follows the reloads.
func New(cfg config.Source, st *store.Store) *Service { return &Service{cfg: cfg, st: st} }

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// CheckFlags checks the rules that need no config: exactly one of Task, Analyze and Plan, opencode only for a task,
// no scope on a plan and a valid scope (see SCENARIOS PK-7, SC-1, PL-1).
func (r TaskRequest) CheckFlags() error {
	set := 0
	for _, text := range []string{r.Task, r.Analyze, r.Plan} {
		if strings.TrimSpace(text) != "" {
			set++
		}
	}
	switch {
	case set > 1:
		return invalidf("more than one of task, analyze and plan; give exactly one")
	case set == 0:
		return invalidf("no task text; give the task, the analysis question or the plan goal")
	case r.Worker == KindOpencode && strings.TrimSpace(r.Task) == "":
		return invalidf("worker %s without a task; opencode takes owner tasks only, never analyses or plans", KindOpencode)
	case strings.TrimSpace(r.Plan) != "" && len(r.AllowedPaths) > 0:
		return invalidf("allowed_paths on a plan; the plan gives each of its tasks its own scope")
	case r.Branch == "" && r.PR != 0:
		return invalidf("pr %d without a branch; name the PR's head branch with branch", r.PR)
	case r.PR < 0:
		return invalidf("pr %d; a PR number is above 0", r.PR)
	case r.Priority != "" && !slices.Contains(model.AllPriorities, r.Priority):
		return invalidf("priority %q is unknown; use %s, %s or %s", r.Priority, model.PriorityHigh,
			model.PriorityNormal, model.PriorityLow)
	case r.Size != "" && !slices.Contains(model.AllSizes, r.Size):
		return invalidf("size %q is unknown; use %s, %s or %s", r.Size, model.SizeS, model.SizeM, model.SizeL)
	case r.Backlog && (r.Branch != "" || r.PR != 0 || r.FixFor != ""):
		return invalidf("backlog with a branch, a PR or fix-for; a backlog idea is not started work, drop one of them")
	case r.Branch != "" && strings.TrimSpace(r.Task) == "":
		return invalidf("branch %q without a task; only an owner task continues a branch", r.Branch)
	case r.Branch != "" && (strings.HasPrefix(r.Branch, "-") || strings.ContainsFunc(r.Branch, badBranchRune)):
		return invalidf("branch %q has a space, a control character or a leading dash; give a pushed branch name",
			r.Branch)
	}
	if err := scope.Validate(r.AllowedPaths); err != nil {
		return fmt.Errorf("%w: allowed_paths: %w", ErrInvalid, err)
	}
	return r.checkFoundBy()
}

func badBranchRune(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

// Validate checks r against the config and returns the project it names.
func (r TaskRequest) Validate(cfg config.Config) (config.Project, error) {
	p, ok := cfg.Project(r.Project)
	if !ok {
		return config.Project{}, fmt.Errorf("%w: %q; configured: %s", ErrUnknownProject, r.Project,
			strings.Join(cfg.ProjectNames(), ", "))
	}
	if err := r.CheckFlags(); err != nil {
		return p, err
	}
	kindName := cmp.Or(r.Worker, p.WorkerKind)
	kind, ok := cfg.WorkerKinds[kindName]
	if !ok {
		return p, invalidf("worker kind %q is not configured; use one of the kinds in worker-kinds.yaml", kindName)
	}
	if kindName == KindOpencode {
		if cfg.Forges[p.Forge].Kind != config.ForgeGitHub {
			return p, invalidf("worker %s on project %s: opencode runs for GitHub projects only", KindOpencode, p.Name)
		}
		if strings.TrimSpace(r.Task) == "" {
			return p, invalidf("worker %s on an analysis; opencode never runs analyses", KindOpencode)
		}
		if r.Branch != "" {
			return p, invalidf("branch %q on worker %s; opencode works in a sandbox clone, use a Claude worker", r.Branch,
				KindOpencode)
		}
	}
	if r.Branch != "" && r.Branch == p.Base {
		return p, invalidf("branch %q is project %s's base branch; name a feature branch", r.Branch, p.Name)
	}
	if r.Model != "" && !slices.Contains(kind.Models, r.Model) {
		return p, invalidf("model %q is not a model of worker kind %s (%s); pick one of its models", r.Model, kindName,
			strings.Join(kind.Models, ", "))
	}
	return p, nil
}

// Enqueue validates r and queues it as a task in one transaction; nothing is queued on an error.
func (s *Service) Enqueue(ctx context.Context, r TaskRequest) (model.Task, error) {
	var id model.TaskID
	if err := s.readTree(ctx, &r); err != nil {
		return model.Task{}, err
	}
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = Queue(ctx, tx, s.cfg.Current(), r)
		return err
	})
	if err != nil {
		return model.Task{}, err
	}
	return s.st.Task(ctx, id)
}

// Queue validates r against cfg and creates its task inside tx, so a caller can queue several tasks in one
// transition (SCENARIOS PL-4); it returns the task's ID.
func Queue(ctx context.Context, tx *store.Tx, cfg config.Config, r TaskRequest) (model.TaskID, error) {
	p, err := r.Validate(cfg)
	if err != nil {
		return "", err
	}
	// Before any finding, so a re-import skips a queued line however thin it is.
	if r.ID != "" {
		if _, err := tx.Task(ctx, r.ID); err == nil {
			return "", fmt.Errorf("%w: %q", ErrExists, r.ID)
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
	}
	var ended []model.IntakeWarning
	for _, dep := range r.After {
		d, archived, err := waitTarget(ctx, tx, dep)
		if err != nil {
			return "", err
		}
		if err := checkEnd(ctx, tx, dep); err != nil {
			return "", err
		}
		if err := checkReach(cfg, d, archived, r.levelOf(dep)); err != nil {
			return "", err
		}
		if w, ok := afterFinding(r.ID, d); ok {
			ended = append(ended, w)
		}
	}
	var notice []model.IntakeWarning
	if r.Check && strings.TrimSpace(r.Task) != "" && len(r.AllowedPaths) == 0 && len(p.DefaultAllowedPaths) > 0 {
		r.AllowedPaths = slices.Clone(p.DefaultAllowedPaths)
		notice = []model.IntakeWarning{{Code: WarnDefaultScope, Message: fmt.Sprintf(
			"no --allow; allowed_paths is the project's default_allowed_paths: %s", strings.Join(r.AllowedPaths, ", "))}}
	}
	task := r.task()
	task.Warnings = notice
	if task.Lane, err = laneOf(p, r); err != nil {
		return "", err
	}
	if r.Check && strings.TrimSpace(r.Task) != "" {
		thin := r.findings(p.Intake)
		found := append(slices.Clone(thin), ended...)
		// readTree left no tree for a default scope: that is the project's config, not this task's mistake.
		found = append(found, r.tree.pathFindings(r.AllowedPaths)...)
		if kind := cmp.Or(r.Worker, p.WorkerKind); cfg.WorkerKinds[kind].IsWeak() {
			weak := r.weakFindings(p.Intake)
			if len(thin)+len(weak) > 0 {
				found = append(found, weak...)
				if !r.rerouteTo(cfg, p) {
					return "", &ThinError{Warnings: findingsOf(found), Lane: task.Lane, Strict: true, Weak: kind}
				}
				task.WorkerKind = config.DefaultWorkerKind
				found = append(found, model.IntakeWarning{Code: WarnRerouted, Message: fmt.Sprintf(
					"the task is not ready for the weak worker kind %s; queued on %s", kind, config.DefaultWorkerKind)})
			}
		}
		if err := refuseThin(found, task.Lane, p.Intake.Strict, r.AcceptWarnings); err != nil {
			return "", err
		}
		task.Warnings = append(task.Warnings, found...)
	}
	if err := refuseNamedPredecessor(ctx, tx, r, task.Prompt); err != nil {
		return "", err
	}
	if err := refuseNamedForeign(ctx, tx, cfg, r, task.Prompt); err != nil {
		return "", err
	}
	if err := refuseDuplicateFix(ctx, tx, task); err != nil {
		return "", err
	}
	if err := inheritMilestone(ctx, tx, r, &task); err != nil {
		return "", err
	}
	if err := milestone.PlaceTx(ctx, tx, p, &task, r.FixFor != "" || r.PR != 0); err != nil {
		return "", milestoneErr(err)
	}
	if task.ID == "" {
		id, err := tx.NextTaskID(ctx, r.Project)
		if err != nil {
			return "", err
		}
		task.ID = id
	}
	task.FixLane = false
	if err := tx.CreateTask(ctx, task); err != nil {
		return "", err
	}
	if err := joinFixLane(ctx, tx, r, task); err != nil {
		return "", err
	}
	// Role tasks have no dependents, so the reopen asks no question that would need a note.
	if _, err := milestone.JoinedTx(ctx, tx, task); err != nil {
		return "", milestoneErr(err)
	}
	if old := model.TaskID(strings.TrimSpace(r.Replaces)); old != "" {
		switch err := owner.SupersedeTx(ctx, tx, old, task.ID, ""); {
		case errors.Is(err, owner.ErrBadReplacement):
			return "", fmt.Errorf("%w: replaces: %w", ErrInvalid, err)
		case err != nil:
			return "", err
		}
	}
	return task.ID, nil
}

// waitTarget reads the task dep waits on, of any project; archived reports that only its tombstone is left.
func waitTarget(ctx context.Context, tx *store.Tx, dep model.TaskID) (d model.Task, archived bool, err error) {
	d, err = tx.Task(ctx, dep)
	if errors.Is(err, store.ErrNotFound) {
		d, err = tx.TaskRef(ctx, dep)
		archived = true
	}
	if errors.Is(err, store.ErrNotFound) {
		return d, false, invalidf("after %q is no task; list the tasks with 'fanin task list'", dep)
	}
	return d, archived, err
}

// laneOf is the owner's lane of r, checked against p's lanes, else the lane its allowed_paths derive (SCENARIOS CH-65).
func laneOf(p config.Project, r TaskRequest) (string, error) {
	if r.Lane == "" {
		return p.LaneFor(r.AllowedPaths), nil
	}
	if err := p.CheckLane(r.Lane); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return r.Lane, nil
}

func (r TaskRequest) task() model.Task {
	text, shape := r.Task, model.ShapePR
	switch {
	case strings.TrimSpace(r.Analyze) != "":
		text, shape = r.Analyze, model.ShapeAnalysis
	case strings.TrimSpace(r.Plan) != "":
		text, shape = r.Plan, model.ShapePlan
	}
	return model.Task{
		ID: r.ID, Project: r.Project, Title: title(text), Prompt: text, Shape: shape, OwnerTask: true,
		After: r.After, AfterVerified: r.AfterVerified, AfterStarted: r.AfterStarted, OwnerModel: r.Model, WorkerKind: r.Worker, AllowedPaths: r.AllowedPaths,
		Branch: r.Branch, PR: r.PR, Priority: cmp.Or(r.Priority, defaultPriority(r.PR)),
		Labels: r.Labels, Upgrade: r.Upgrade, State: r.state(), Milestone: r.Milestone, Size: r.Size,
		FoundBy: r.FoundBy,
	}
}

// inheritMilestone gives a replacement without a milestone the unfinished milestone of the task it replaces (MS-10).
func inheritMilestone(ctx context.Context, tx *store.Tx, r TaskRequest, task *model.Task) error {
	old := model.TaskID(strings.TrimSpace(r.Replaces))
	if old == "" || task.Milestone != "" {
		return nil
	}
	t, err := tx.Task(ctx, old)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || t.Milestone == "" {
		return err
	}
	m, err := tx.Milestone(ctx, t.Milestone)
	if err != nil {
		return err
	}
	if m.State != model.MilestoneAccepted && m.State != model.MilestoneClosed {
		task.Milestone = t.Milestone
	}
	return nil
}

// milestoneErr maps a refused milestone placement to ErrInvalid.
func milestoneErr(err error) error {
	if errors.Is(err, milestone.ErrRefused) || errors.Is(err, milestone.ErrNotEnabled) ||
		errors.Is(err, store.ErrMilestoneOpen) {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return err
}

// state is the backlog for an idea, else queued.
func (r TaskRequest) state() model.TaskState {
	if r.Backlog {
		return model.TaskBacklog
	}
	return model.TaskQueued
}

// defaultPriority is high for a task that finishes an open PR, so it merges before new work (SCENARIOS CH-7).
func defaultPriority(pr int) model.Priority {
	if pr != 0 {
		return model.PriorityHigh
	}
	return model.PriorityNormal
}

func title(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return cutTitle(line)
}
