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
	"unicode/utf8"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// KindOpencode is the name of the worker kind that runs in the opencode sandbox (see SCENARIOS SP-9).
const KindOpencode = "opencode"

// maxTitleRunes caps the title taken from the first line of a task text.
const maxTitleRunes = 80

// TitleEllipsis marks a title intake cut from a longer first line.
const TitleEllipsis = "…"

// titleTrimSet is the punctuation a cut title never ends in, besides whitespace.
const titleTrimSet = ",;:(-"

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
	// AllowedPaths is the task's file scope; see scope.Validate for its rules (SCENARIOS SC-1).
	AllowedPaths []string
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
	// Force joins the fix lane with FixFor although an open lane task fixes the same cause (SCENARIOS CH-39).
	Force bool
	// Backlog files the task as an idea in the backlog: the scheduler never picks it until the owner promotes it.
	Backlog bool
	// Replaces names a failed or canceled task the new task supersedes (SCENARIOS OA-49).
	Replaces string
	// Milestone names the milestone the task joins and Size its size class (SCENARIOS MS-4, MS-12).
	Milestone model.MilestoneID
	Size      model.Size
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
	return nil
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
	if err := s.checkBrackets(ctx, r); err != nil {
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

// checkBrackets refuses an allowed_paths entry whose unescaped bracket matches no tracked file of the project.
func (s *Service) checkBrackets(ctx context.Context, r TaskRequest) error {
	if s.tracked == nil || !slices.ContainsFunc(r.AllowedPaths, func(p string) bool { return strings.ContainsAny(p, "[]") }) {
		return nil
	}
	p, ok := s.cfg.Current().Project(r.Project)
	if !ok || p.Host != config.HostLocal {
		return nil
	}
	files, err := s.tracked(ctx, p)
	if err != nil {
		return fmt.Errorf("intake: list the tracked files of %s to check allowed_paths: %w", r.Project, err)
	}
	if err := scope.CheckBrackets(r.AllowedPaths, files); err != nil {
		return fmt.Errorf("%w: allowed_paths: %w", ErrInvalid, err)
	}
	return nil
}

// Queue validates r against cfg and creates its task inside tx, so a caller can queue several tasks in one
// transition (SCENARIOS PL-4); it returns the task's ID.
func Queue(ctx context.Context, tx *store.Tx, cfg config.Config, r TaskRequest) (model.TaskID, error) {
	p, err := r.Validate(cfg)
	if err != nil {
		return "", err
	}
	for _, dep := range r.After {
		d, err := tx.Task(ctx, dep)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return "", invalidf("after %q is no task; list the tasks with 'fanin task list'", dep)
		case err != nil:
			return "", err
		case d.Project != r.Project:
			return "", invalidf("after %q belongs to project %s, not %s", dep, d.Project, r.Project)
		}
	}
	task := r.task()
	if err := refuseNamedPredecessor(ctx, tx, r, task.Prompt); err != nil {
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
	} else if _, err := tx.Task(ctx, task.ID); err == nil {
		return "", fmt.Errorf("%w: %q", ErrExists, task.ID)
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	task.FixLane = false
	if err := tx.CreateTask(ctx, task); err != nil {
		return "", err
	}
	if r.FixFor != "" {
		cause := model.CauseOfText("", task.Title+"\n"+task.Prompt)
		if _, _, err := tx.EnterFixLane(ctx, task.ID, task.OwnerTask, cause, r.Force); err != nil {
			return "", err
		}
		if err := linkFix(ctx, tx, r, task.ID); err != nil {
			return "", err
		}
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
		After: r.After, OwnerModel: r.Model, WorkerKind: r.Worker, AllowedPaths: r.AllowedPaths,
		Branch: r.Branch, PR: r.PR, Priority: cmp.Or(r.Priority, defaultPriority(r.PR)),
		Labels: r.Labels, Upgrade: r.Upgrade, State: r.state(), Milestone: r.Milestone, Size: r.Size,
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

// cutTitle returns line unchanged when it has at most maxTitleRunes runes. Otherwise it cuts at the last whitespace
// at or before maxTitleRunes-1 runes, trims trailing whitespace and punctuation of titleTrimSet and appends
// TitleEllipsis; with no whitespace in the second half of that length it cuts hard at maxTitleRunes-1 runes. The
// result never exceeds maxTitleRunes runes and is valid UTF-8.
func cutTitle(line string) string {
	r := []rune(line)
	if len(r) <= maxTitleRunes {
		return line
	}
	keep := maxTitleRunes - utf8.RuneCountInString(TitleEllipsis)
	for i := keep; i >= keep/2; i-- {
		if unicode.IsSpace(r[i]) {
			cut := strings.TrimRightFunc(string(r[:i]), func(c rune) bool {
				return unicode.IsSpace(c) || strings.ContainsRune(titleTrimSet, c)
			})
			if cut != "" {
				return cut + TitleEllipsis
			}
			break
		}
	}
	return string(r[:keep]) + TitleEllipsis
}

// refuseDuplicateFix refuses a CI fix task of a base and checks that an open task of the project already fixes, so
// a hand-queued and an auto-queued fix never both run (SCENARIOS GH-32).
func refuseDuplicateFix(ctx context.Context, tx *store.Tx, task model.Task) error {
	base, checks, ok := model.FixChecks(task.Title)
	if !ok {
		return nil
	}
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		b, c, ok := model.FixChecks(t.Title)
		if ok && b == base && slices.Equal(c, checks) && !t.State.Terminal() {
			return invalidf("a fix of %s on %s is already queued as task %s; wait for it or cancel it first", strings.Join(checks, ", "),
				base, t.ID)
		}
	}
	return nil
}

// refuseNamedPredecessor refuses a text that says it needs an open task of the project that r.After does not name,
// so the task does not start, find its predecessor missing and ask the owner (SCENARIOS IN-6).
func refuseNamedPredecessor(ctx context.Context, tx *store.Tx, r TaskRequest, text string) error {
	tasks, err := tx.ProjectTasks(ctx, r.Project)
	if err != nil {
		return err
	}
	for _, p := range model.NamedPredecessors(text, tasks) {
		if p.ID == r.ID || slices.Contains(r.After, p.ID) || strings.TrimSpace(r.Replaces) == string(p.ID) {
			continue
		}
		return invalidf("the text needs task %s (%s), which is still open; queue it with --after %s", p.ID, p.Title, p.ID)
	}
	return nil
}
