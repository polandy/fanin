// Package verifymaintain queues the verify-maintain task of each project with a verify skill: weekly and after a
// merge on a path the skill's feature map covers (docs/dev/spec/verify.md, "The maintain skill"; SCENARIOS VF-29).
package verifymaintain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	// TimerKind is the kind of a project's weekly timer row.
	TimerKind = "verify-maintain"
	// CursorPrefix starts the event cursor key of a project's merge scan; the rest is the project name.
	CursorPrefix = "verify-maintain:"
	// PollEvery is the wait between two passes of Run.
	PollEvery = time.Minute
	// RetryWait is the wait after a failed pass.
	RetryWait = time.Minute
	skillsRel = ".claude/skills"
	originRef = "origin/"
	featureMD = ".md"
	// idWeekly and idMerge name the task of a weekly due date and of a merged event, so a replay queues nothing more.
	idWeekly = "%s-verify-maintain-%d"
	idMerge  = "%s-verify-maintain-m%d"
)

// The causes of a pass, logged with the project.
const (
	// LogQueued is logged for a queued task.
	LogQueued = "verifymaintain: task queued"
	// LogOpen is logged when an open task of the skill makes a trigger queue none.
	LogOpen = "verifymaintain: a verify-maintain task is already open; none queued"
	// LogNoPR is logged for a merged event without a PR number; it is passed over.
	LogNoPR = "verifymaintain: merged event names no PR; not checked"
	// LogNoMap is logged at debug level for a merge in a project whose skill has no feature map on the base branch.
	LogNoMap = "verifymaintain: no feature map on the base branch; merge not checked"
	// LogBadMap is logged for a merge in a project whose feature map does not parse; the weekly task covers it.
	LogBadMap = "verifymaintain: feature map invalid; merge not checked"
	// LogFailed is logged for a failed pass; Run tries again after RetryWait.
	LogFailed = "verifymaintain: pass failed; retrying"
)

// SkippedDetail is the detail of the verify_maintain_skipped event of a skill dir missing on the base branch.
const SkippedDetail = "weekly verify-maintain task not queued: %s is not on %s; run `fanin verify init %s` or set verify_run.maintain.schedule: off"

// eventPage bounds the merged events one pass reads per project.
const eventPage = 100

// Files reads the paths a project's PR changed; the forge seam of fanind.
type Files interface {
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}

// Deps are the Service's collaborators.
type Deps struct {
	Config config.Source
	Store  *store.Store
	Runner runtime.Runner
	Intake intake.Enqueuer
	// Files reads a merged PR's files; nil checks no merge.
	Files Files
	Clock clock.Clock
	// Log is nil for no logging.
	Log *slog.Logger
}

// Service queues verify-maintain tasks.
type Service struct{ d Deps }

// New returns a Service; every dependency but Files and Log is required.
func New(d Deps) (*Service, error) {
	if d.Config == nil || d.Store == nil || d.Runner == nil || d.Intake == nil || d.Clock == nil {
		return nil, errors.New("verifymaintain: Deps.Config, Store, Runner, Intake and Clock are required; wire them in fanind")
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}, nil
}

// Run passes until ctx ends; a failed pass is logged and tried again.
func (s *Service) Run(ctx context.Context) {
	for {
		wait := PollEvery
		if err := s.Pass(ctx); err != nil {
			s.d.Log.ErrorContext(ctx, LogFailed, "err", err, "retry", RetryWait)
			wait = RetryWait
		}
		select {
		case <-ctx.Done():
			return
		case <-s.d.Clock.After(wait):
		}
	}
}

// Pass arms the weekly timers, fires the due ones and checks the merges since the last pass.
func (s *Service) Pass(ctx context.Context) error {
	cfg := s.d.Config.Current()
	if err := s.arm(ctx, cfg); err != nil {
		return err
	}
	return errors.Join(s.fire(ctx, cfg), s.merges(ctx, cfg))
}

// weekly is p's weekly time; ok is false without verify_run or with the schedule off.
func weekly(p config.Project) (config.Weekly, bool, error) {
	if p.VerifyRun == nil {
		return config.Weekly{}, false, nil
	}
	w, ok, err := p.VerifyRun.Maintain.Weekly()
	if err != nil {
		return config.Weekly{}, false, fmt.Errorf("verifymaintain: project %s: %w", p.Name, err)
	}
	return w, ok, nil
}

// arm keeps one weekly timer per project that wants one, on its schedule, and disarms the rest.
func (s *Service) arm(ctx context.Context, cfg config.Config) error {
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("verifymaintain: read the armed timers: %w", err)
	}
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		have := map[string]bool{}
		for _, tm := range armed {
			if tm.Kind != TimerKind {
				continue
			}
			p, ok := cfg.Project(tm.Project)
			w, want, err := weekly(p)
			if err != nil {
				return err
			}
			if ok && want && !have[p.Name] && w.On(tm.DueAt.In(s.d.Clock.Now().Location())) {
				have[p.Name] = true
				continue
			}
			if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
				return err
			}
		}
		for _, p := range cfg.Projects {
			w, want, err := weekly(p)
			if err != nil {
				return err
			}
			if !want || have[p.Name] {
				continue
			}
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, Kind: TimerKind, DueAt: w.Next(s.d.Clock.Now())}); err != nil {
				return err
			}
		}
		return nil
	})
}

// fire queues the task of every due weekly timer and arms its next date after now; missed dates fire once.
func (s *Service) fire(ctx context.Context, cfg config.Config) error {
	due, err := s.d.Store.DueTimers(ctx)
	if err != nil {
		return fmt.Errorf("verifymaintain: read the due timers: %w", err)
	}
	var errs []error
	for _, tm := range due {
		if tm.Kind != TimerKind {
			continue
		}
		p, _ := cfg.Project(tm.Project)
		w, want, err := weekly(p)
		if err == nil && !want {
			continue
		}
		if err == nil {
			err = s.queueWeekly(ctx, p, model.TaskID(fmt.Sprintf(idWeekly, p.Name, tm.DueAt.Unix())))
		}
		if err == nil {
			err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
					return err
				}
				_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, Kind: TimerKind, DueAt: w.Next(s.d.Clock.Now())})
				return err
			})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("verifymaintain: weekly task of %s: %w", tm.Project, err))
		}
	}
	return errors.Join(errs...)
}

// queueWeekly queues the weekly task of p, or records why it cannot: a skill dir missing on the base branch.
func (s *Service) queueWeekly(ctx context.Context, p config.Project, id model.TaskID) error {
	open, err := s.open(ctx, p)
	if err != nil || open {
		return err
	}
	files, err := s.skillFiles(ctx, p)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		dir, ref := skillDir(p), originRef+p.Base
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventVerifyMaintainSkipped, Project: p.Name,
				Detail: fmt.Sprintf(SkippedDetail, dir, ref, p.Name)})
			return err
		})
	}
	return s.enqueue(ctx, p, id, "the weekly upkeep")
}

// merges checks the merged events of each project after its cursor and moves the cursor past each one checked; a
// project without a cursor starts at the newest event.
func (s *Service) merges(ctx context.Context, cfg config.Config) error {
	if s.d.Files == nil {
		return nil
	}
	cursors, err := s.d.Store.EventCursors(ctx)
	if err != nil {
		return fmt.Errorf("verifymaintain: read the event cursors: %w", err)
	}
	var errs []error
	for _, p := range cfg.Projects {
		if p.VerifyRun == nil || !p.VerifyRun.Maintain.OnMappedMerge {
			continue
		}
		if err := s.projectMerges(ctx, p, cursors); err != nil {
			errs = append(errs, fmt.Errorf("verifymaintain: merges of %s: %w", p.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) projectMerges(ctx context.Context, p config.Project, cursors map[string]int64) error {
	key := CursorPrefix + p.Name
	cur, ok := cursors[key]
	if !ok {
		last, err := s.d.Store.LastEventSeq(ctx)
		if err != nil {
			return err
		}
		return s.d.Store.SaveEventCursors(ctx, map[string]int64{key: last})
	}
	evs, err := s.d.Store.ProjectEventsAfter(ctx, p.Name, model.EventMerged, cur)
	if err != nil {
		return err
	}
	if len(evs) > eventPage {
		evs = evs[:eventPage]
	}
	for _, ev := range evs {
		if err := s.merged(ctx, p, ev); err != nil {
			return err
		}
		if err := s.d.Store.SaveEventCursors(ctx, map[string]int64{key: ev.Seq}); err != nil {
			return err
		}
	}
	return nil
}

// merged queues the task when the merge of ev changed a file a feature maps while no file of the map changed.
func (s *Service) merged(ctx context.Context, p config.Project, ev model.Event) error {
	log := s.d.Log.With("project", p.Name, "task_id", ev.TaskID)
	pr, ok := prOf(ev)
	if !ok {
		log.WarnContext(ctx, LogNoPR, "seq", ev.Seq)
		return nil
	}
	features, err := s.features(ctx, p)
	if errors.Is(err, featuremap.ErrInvalid) || errors.Is(err, featuremap.ErrDuplicate) {
		log.WarnContext(ctx, LogBadMap, "err", err)
		return nil
	}
	if err != nil {
		return err
	}
	if len(features) == 0 {
		log.DebugContext(ctx, LogNoMap, "skill", p.VerifyRun.Skill)
		return nil
	}
	files, err := s.d.Files.PRFiles(ctx, p, pr)
	if err != nil {
		return fmt.Errorf("read the files of PR #%d: %w", pr, err)
	}
	touched := featuremap.TouchedWithoutUpdate(files, features)
	if len(touched) == 0 {
		return nil
	}
	open, err := s.open(ctx, p)
	if err != nil || open {
		return err
	}
	names := make([]string, len(touched))
	for i, f := range touched {
		names[i] = f.Name
	}
	why := fmt.Sprintf("the merge of PR #%d changed paths of the features %s", pr, strings.Join(names, ", "))
	return s.enqueue(ctx, p, model.TaskID(fmt.Sprintf(idMerge, p.Name, ev.Seq)), why)
}

// prOf is the PR number of a merged event; ok is false without one.
func prOf(ev model.Event) (int, bool) {
	pr, err := strconv.Atoi(ev.Attrs[model.AttrPR])
	return pr, err == nil && pr > 0
}

// open reports whether p has a verify-maintain task that is not done: queued, running or with an open PR.
func (s *Service) open(ctx context.Context, p config.Project) (bool, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("read the tasks of %s: %w", p.Name, err)
	}
	if slices.ContainsFunc(tasks, func(t model.Task) bool {
		return !t.State.Terminal() && slices.Contains(t.Labels, model.LabelVerifyMaintain)
	}) {
		s.d.Log.InfoContext(ctx, LogOpen, "project", p.Name)
		return true, nil
	}
	return false, nil
}

func (s *Service) enqueue(ctx context.Context, p config.Project, id model.TaskID, why string) error {
	_, err := s.d.Intake.Enqueue(ctx, intake.TaskRequest{ID: id, Project: p.Name, Task: prompt(p, why),
		AllowedPaths: []string{AllowedPaths(p.VerifyRun.Skill)}, Labels: []string{model.LabelVerifyMaintain}})
	if err != nil && !errors.Is(err, intake.ErrExists) {
		return fmt.Errorf("queue %s: %w", id, err)
	}
	s.d.Log.InfoContext(ctx, LogQueued, "project", p.Name, "task_id", id, "why", why)
	return nil
}

// AllowedPaths is the scope of a maintain task of skill: its directory and nothing else.
func AllowedPaths(skill string) string { return skillsRel + "/" + skill + "/**" }

func prompt(p config.Project, why string) string {
	dir := skillDir(p) + "/"
	return fmt.Sprintf(`chore(verify): maintain the %s skill of %s

Keep the verify skill of project %s and its feature map honest; fanind queued this for %s.

1. Run the skill %s: it is provisioned outside this worktree and loaded for you (there is nothing of it to commit).
2. Drive every feature of %s live, as it describes, and correct the skill and its map where they drifted.
3. Ship at most one PR of proven corrections; with nothing to correct ship none and report nothing.
4. A behaviour that is broken in the product is a fix task through fanin_task_add, never an edit of the map that hides it.

%s

EVIDENCE_DIR is set to this run's own evidence directory and fanind ran the project's verify_run.maintain.setup before
you started: call the skill's helpers with no VAR=value prefix and no export.

Scope: only %s. Do not touch app code, tests, config or docs outside it.`,
		p.VerifyRun.Skill, p.Name, p.Name, why, skills.MaintainVerify, dir, featuremap.Rules(), dir)
}
