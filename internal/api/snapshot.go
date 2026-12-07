package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/palette"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

func init() { RegisterBuiltin(registerSnapshot) }

func registerSnapshot(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/snapshot", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The cursor first: an event committed while we read is then replayed by the stream, never lost.
			seq, err := s.Source().LastEventSeq(r.Context())
			if err != nil {
				s.Logger().ErrorContext(r.Context(), "api: snapshot", "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: read last event: "+err.Error())
				return
			}
			window, err := doneWindow(r)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			snap, err := buildSnapshot(s, r, seq, window)
			if err != nil {
				s.Logger().ErrorContext(r.Context(), "api: snapshot", "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
				return
			}
			body, err := json.Marshal(snap)
			if err != nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "encode the snapshot: "+err.Error())
				return
			}
			tag := snapshotETag(body)
			if matchesETag(r, tag) {
				writeNotModified(w, tag)
				return
			}
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(append(body, '\n'))
		})
	}})
}

// snapshotETag names the encoded snapshot, so any change a client could see, event or not, changes the tag.
func snapshotETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:etagBytes]) + `"`
}

// Snapshot bounds: done tasks finished within DefaultDoneSince (overridden by ?done_since=), at most DoneLimit of them,
// and the newest DecisionLimit worker decisions plus every open one.
const (
	DefaultDoneSince = 7 * 24 * time.Hour
	DoneLimit        = 200
	DecisionLimit    = 50
)

// doneWindow reads ?done_since= as a positive duration; absent it is DefaultDoneSince.
func doneWindow(r *http.Request) (time.Duration, error) {
	raw := r.URL.Query().Get("done_since")
	if raw == "" {
		return DefaultDoneSince, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("done_since %q is not a positive duration; use e.g. 72h", raw)
	}
	return d, nil
}

// snapFacts is what one snapshot reads from the store before it shapes any section.
type snapFacts struct {
	tasks       []model.Task
	questions   []model.OwnerQuestion
	done        []model.Task
	doneIDs     map[model.TaskID]bool
	doneOmitted int
	holds       []model.Hold
	locks       []model.Lock
	latest      []model.Event
	pauses      []store.Pause
	runs        map[model.TaskID][]model.Run
	nudges      map[model.RunID]map[string]int
	verdicts    map[model.TaskID]model.Event
}

// taskIndex is what the open tasks and their runs say about the rest of the snapshot.
type taskIndex struct {
	projects map[string]bool
	// used counts the unfinished runs per worker host (SCENARIOS UI-9).
	used map[string]int
	// live are the holders a lock may name and still be held: open tasks and their unfinished runs.
	live map[string]bool
	// unparsed are the waiting reasons of the tasks whose latest gate verdict could not be read.
	unparsed map[string]string
	// open are the PRs the started, unmerged tasks of each project hold open (SCENARIOS CH-8).
	open map[string][]model.OpenPR
	// slots counts the runs that hold a slot of max_parallel per project (SCENARIOS CH-9).
	slots   map[string]int
	started map[model.TaskID]bool
}

func buildSnapshot(s *Server, r *http.Request, seq int64, window time.Duration) (wire.Snapshot, error) {
	ctx := r.Context()
	f, err := s.readFacts(ctx, window)
	if err != nil {
		return wire.Snapshot{}, err
	}
	snap := newSnapshot(s, seq)
	snap.DoneOmitted = f.doneOmitted
	if err := s.headSection(ctx, &snap); err != nil {
		return wire.Snapshot{}, err
	}
	idx, err := s.taskSection(ctx, &snap, f)
	if err != nil {
		return wire.Snapshot{}, err
	}
	if err := s.recordSection(ctx, &snap, f, idx); err != nil {
		return wire.Snapshot{}, err
	}
	if err := s.projectSection(ctx, &snap, f, idx); err != nil {
		return wire.Snapshot{}, err
	}
	return snap, s.hostSection(ctx, &snap, idx)
}

// newSnapshot is an empty snapshot whose lists encode as [], never null.
func newSnapshot(s *Server, seq int64) wire.Snapshot {
	snap := wire.Snapshot{
		Version: version.Version,
		Commit:  version.CommitID(),
		Tasks:   []wire.Task{}, Runs: []wire.Run{}, Questions: []wire.Question{}, Holds: []wire.Hold{},
		Locks: []wire.Lock{}, Latest: []wire.Event{}, Board: []wire.BoardProject{}, Hosts: []wire.Host{},
		MergedToday: []wire.MergedTask{}, Tokens: []wire.TokenTotal{}, ProjectInfo: []wire.ProjectInfo{}, LastSeq: seq,
		Leases: []wire.Lease{}, Milestones: []wire.Milestone{}, WorkerDecisions: []wire.Decision{},
		Drain: wire.Drain{Draining: s.cfg.Drain.On(), Verifying: s.cfg.Drain.Verifying()},
	}
	snap.ForgeLimits = []wire.ForgeLimit{}
	if s.cfg.ForgeLimits != nil {
		snap.ForgeLimits = append(snap.ForgeLimits, s.cfg.ForgeLimits()...)
	}
	return snap
}

// readFacts reads the store sections of the snapshot; the runs, nudges and verdicts of all open tasks take one query each.
func (s *Server) readFacts(ctx context.Context, window time.Duration) (snapFacts, error) {
	src := s.Source()
	var f snapFacts
	var err error
	if f.tasks, err = src.OpenTasks(ctx); err != nil {
		return f, fmt.Errorf("read tasks: %w", err)
	}
	if f.questions, err = src.OpenQuestions(ctx); err != nil {
		return f, fmt.Errorf("read questions: %w", err)
	}
	if f.done, f.doneOmitted, err = src.DoneSince(ctx, s.Clock().Now().Add(-window), DoneLimit); err != nil {
		return f, fmt.Errorf("read done tasks: %w", err)
	}
	if f.holds, err = src.AllHolds(ctx); err != nil {
		return f, fmt.Errorf("read holds: %w", err)
	}
	if f.locks, err = src.Locks(ctx); err != nil {
		return f, fmt.Errorf("read locks: %w", err)
	}
	if f.latest, err = src.LatestEvents(ctx); err != nil {
		return f, fmt.Errorf("read latest events: %w", err)
	}
	if f.pauses, err = src.Pauses(ctx); err != nil {
		return f, fmt.Errorf("read the project pause flags: %w", err)
	}
	ids := make([]model.TaskID, 0, len(f.tasks))
	for _, t := range f.tasks {
		ids = append(ids, t.ID)
	}
	if f.runs, err = src.RunsOf(ctx, ids); err != nil {
		return f, fmt.Errorf("read runs of the open tasks: %w", err)
	}
	if f.nudges, err = src.NudgeCountsOf(ctx, ids); err != nil {
		return f, fmt.Errorf("count the nudges of the open tasks: %w", err)
	}
	if f.verdicts, err = src.LatestVerdictsOf(ctx, ids); err != nil {
		return f, fmt.Errorf("read the gate verdicts of the open tasks: %w", err)
	}
	f.doneIDs, err = s.doneWaits(ctx, f)
	return f, err
}

// doneWaits is the ids of the done tasks the open ones wait on: those of the window, and by one read the older ones.
func (s *Server) doneWaits(ctx context.Context, f snapFacts) (map[model.TaskID]bool, error) {
	out := make(map[model.TaskID]bool, len(f.done))
	for _, t := range f.done {
		out[t.ID] = true
	}
	var missing []model.TaskID
	for _, t := range f.tasks {
		for _, id := range t.After {
			if !out[id] {
				missing = append(missing, id)
			}
		}
	}
	older, err := s.Source().DoneIDsOf(ctx, missing)
	if err != nil {
		return nil, fmt.Errorf("read which waits are done: %w", err)
	}
	for id := range older {
		out[id] = true
	}
	return out, nil
}

// headSection sets the drains, leases, milestones and the deploy record.
func (s *Server) headSection(ctx context.Context, snap *wire.Snapshot) error {
	src := s.Source()
	deployDrain, on, err := src.DeployDrain(ctx)
	if err != nil {
		return fmt.Errorf("read the deploy drain: %w", err)
	}
	if on {
		snap.Drain.Deploy = &wire.DeployDrain{Since: deployDrain.Since, Until: deployDrain.Until}
	}
	leases, err := src.Leases(ctx)
	if err != nil {
		return fmt.Errorf("read leases: %w", err)
	}
	for _, l := range leases {
		snap.Leases = append(snap.Leases, wire.Lease{Project: l.Project, TaskID: string(l.TaskID), Kind: string(l.Kind),
			Subject: l.Subject, TakenAt: l.TakenAt, ExpiresAt: l.ExpiresAt})
	}
	if snap.Milestones, err = snapshotMilestones(ctx, s); err != nil {
		return err
	}
	if s.cfg.StateDir == "" {
		return nil
	}
	rec, err := deploy.Read(s.cfg.StateDir)
	if err != nil {
		return err
	}
	pending, err := pendingTasks(ctx, src, rec)
	if err != nil {
		return err
	}
	snap.Deploy = &wire.Deploy{Running: snap.Commit, Merged: rec.Merged, Deployed: rec.Deployed,
		Behind: deploy.Behind(snap.Commit, rec), Pending: pending}
	return nil
}

// taskSection lists the open tasks and their runs, without the task text, and indexes what they say about the rest.
func (s *Server) taskSection(ctx context.Context, snap *wire.Snapshot, f snapFacts) (taskIndex, error) {
	idx := taskIndex{projects: map[string]bool{}, used: map[string]int{}, live: map[string]bool{},
		unparsed: map[string]string{}, open: map[string][]model.OpenPR{}, slots: map[string]int{},
		started: map[model.TaskID]bool{}}
	for _, t := range f.tasks {
		dto := taskDTO(t)
		dto.Prompt = ""
		s.resolveAfter(ctx, t, &dto)
		if ev, ok := f.verdicts[t.ID]; ok {
			if reason := s.applyVerdict(ctx, t, &dto, ev); reason != "" {
				idx.unparsed[dto.ID] = reason
			}
		}
		snap.Tasks = append(snap.Tasks, dto)
		idx.projects[t.Project] = true
		idx.live[string(t.ID)] = true
		runs := f.runs[t.ID]
		if o, ok := model.HeldPR(t, runs); ok {
			idx.open[t.Project] = append(idx.open[t.Project], o)
		}
		idx.started[t.ID] = len(runs) > 0
		if n := len(runs); n > 0 && model.HoldsSlot(t, runs[n-1]) {
			idx.slots[t.Project]++
		}
		for _, run := range runs {
			rd := runDTO(run, t, s.cfg.Kinds)
			rd.Nudges = f.nudges[run.ID]
			snap.Runs = append(snap.Runs, rd)
			if !run.State.Terminal() {
				idx.live[string(run.ID)] = true
				if run.Worker.Host != "" {
					idx.used[run.Worker.Host]++
				}
			}
		}
	}
	return idx, nil
}

// recordSection lists the questions, holds, locks, latest events, token sums and worker decisions.
func (s *Server) recordSection(ctx context.Context, snap *wire.Snapshot, f snapFacts, idx taskIndex) error {
	src := s.Source()
	for _, q := range f.questions {
		snap.Questions = append(snap.Questions, questionDTO(q))
		idx.projects[q.Project] = true
	}
	for _, h := range f.holds {
		snap.Holds = append(snap.Holds, holdDTO(h))
		idx.projects[h.Project] = true
	}
	now := s.Clock().Now()
	for _, l := range f.locks {
		snap.Locks = append(snap.Locks, wire.Lock{Project: l.Project, Holder: l.Holder, AcquiredAt: l.AcquiredAt,
			ExpiresAt: l.ExpiresAt, Stale: l.Expired(now) || !idx.live[l.Holder]})
		idx.projects[l.Project] = true
	}
	for _, ev := range f.latest {
		snap.Latest = append(snap.Latest, eventDTO(ev))
		if ev.Project != "" {
			idx.projects[ev.Project] = true
		}
	}
	totals, err := src.TokenTotals(ctx)
	if err != nil {
		return fmt.Errorf("read token totals: %w", err)
	}
	for _, g := range totals {
		snap.Tokens = append(snap.Tokens, tokenDTO(g))
	}
	if snap.TaskTokens, err = taskTokens(ctx, src); err != nil {
		return err
	}
	snap.WorkerDecisions, snap.WorkerDecisionsTotal, err = workerDecisions(ctx, s)
	return err
}

// projectSection derives the per-project info, the waiting reasons, the board, the stages and merged_today.
func (s *Server) projectSection(ctx context.Context, snap *wire.Snapshot, f snapFacts, idx taskIndex) error {
	snap.Projects = projectOrder(s.Projects(), idx.projects)
	lane := classify(f.tasks, f.holds, idx.open)
	for _, p := range snap.Projects {
		info := projectInfo(p, pauseOf(f.pauses, p), s.cfg.ProjectInfo)
		info.SlotsUsed = idx.slots[p]
		for _, o := range lane[p] {
			switch o.Class {
			case model.ClassActive:
				info.ActivePRs++
			case model.ClassParked:
				info.ParkedPRs++
			}
		}
		snap.ProjectInfo = append(snap.ProjectInfo, info)
	}
	setWaiting(snap, waitFacts{tasks: f.tasks, done: f.doneIDs,
		skips: pileUps(f.tasks, f.holds, idx.open, snap.ProjectInfo, true), questions: f.questions, started: idx.started})
	var err error
	snap.Board, err = buildBoard(ctx, s.Source(), *snap, f.done, f.doneIDs, idx.unparsed,
		pileUps(f.tasks, f.holds, idx.open, snap.ProjectInfo, false))
	if err != nil {
		return err
	}
	for i := range snap.ProjectInfo {
		snap.ProjectInfo[i].SlotsNote = slotsNote(snap.ProjectInfo[i], snap.Tasks)
	}
	setStages(snap)
	snap.MergedToday = mergedToday(f.done, s.Clock().Now())
	return nil
}

// hostSection lists the fleet's hosts with their load; a daemon without a fleet lists none.
func (s *Server) hostSection(ctx context.Context, snap *wire.Snapshot, idx taskIndex) error {
	if s.cfg.Fleet == nil {
		return nil
	}
	hosts, err := s.cfg.Fleet.Hosts(ctx)
	if err != nil {
		return fmt.Errorf("read hosts: %w", err)
	}
	snap.Hosts = s.hostLoad(hostsDTO(hosts), idx.used, s.Clock().Now())
	return nil
}

// projectOrder lists the configured projects in order, then every other project in seen, sorted.
func projectOrder(configured []string, seen map[string]bool) []string {
	out := make([]string, 0, len(configured)+len(seen))
	known := make(map[string]bool, len(configured))
	for _, p := range configured {
		out = append(out, p)
		known[p] = true
	}
	var rest []string
	for p := range seen {
		if !known[p] {
			rest = append(rest, p)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// ProjectColor is the colour of project and where it comes from: override when set, else the derived one. An
// override outside the palette is palette.ErrUnknown (SCENARIOS UI-5, UI-6).
func ProjectColor(project, override string) (color, source string, err error) {
	color, err = palette.Of(project, override)
	if err != nil {
		return "", "", err
	}
	if override != "" {
		return color, wire.ColorOverride, nil
	}
	return color, wire.ColorDerived, nil
}

func taskDTO(t model.Task) wire.Task {
	after := make([]string, 0, len(t.After))
	for _, id := range t.After {
		after = append(after, string(id))
	}
	return wire.Task{
		ID: string(t.ID), Project: t.Project, Title: t.Title, Prompt: t.Prompt, Shape: string(t.Shape),
		State: string(t.State), OwnerTask: t.OwnerTask, Priority: string(t.Priority), After: after, Model: t.Model(), ModelRule: t.ModelRule, Labels: t.Labels,
		Upgrade: t.Upgrade, FixLane: t.FixLane, DuplicateOf: string(t.DuplicateOf), Milestone: string(t.Milestone), Size: string(t.Size), Worker: t.WorkerKind, AllowedPaths: t.AllowedPaths, Branch: t.Branch, PR: t.PR, Revision: t.Revision, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// runDTO is the wire form of run r of task t; kinds may be nil.
func runDTO(r model.Run, t model.Task, kinds KindResolver) wire.Run {
	out := wire.Run{
		ID: string(r.ID), TaskID: string(r.TaskID), Number: r.Number, Slot: r.Slot, Branch: r.Branch,
		State: string(r.State), StartedAt: r.StartedAt, EndedAt: r.EndedAt, ContextPct: r.Budget.ContextPct,
		Host: r.Worker.Host, Agent: r.Worker.Agent, Model: t.Model(),
		Budget: wire.Budget{
			FixRounds: r.Budget.FixRounds, ReviewNudges: r.Budget.ReviewNudges, Stalls: r.Budget.Stalls,
			InputTokens: r.Budget.InputTokens, OutputTokens: r.Budget.OutputTokens, TotalTokens: r.Budget.TotalTokens,
		},
	}
	if kinds != nil {
		out.Kind, out.Runtime = kinds(t.Project, t.WorkerKind)
	}
	if r.Result != nil {
		out.Result = &wire.Result{Kind: string(r.Result.Kind), PR: r.Result.PR, Branch: r.Result.Branch,
			Issue: r.Result.Issue, IssueURL: r.Result.IssueURL, Text: r.Result.Text, Reason: string(r.Result.Reason),
			Test: r.Result.Test}
	}
	return out
}

func questionDTO(q model.OwnerQuestion) wire.Question {
	opts := make([]wire.Option, 0, len(q.Options))
	for _, o := range q.Options {
		opts = append(opts, wire.Option{Label: o.Label, Description: o.Description, FreeText: o.FreeText})
	}
	state := wire.QuestionOpen
	if q.Answer != "" || !q.AnsweredAt.IsZero() {
		state = wire.QuestionAnswered
	}
	return wire.Question{ID: q.ID, State: state, TaskID: string(q.TaskID), RunID: string(q.RunID), Project: q.Project,
		Kind: string(q.Kind), AllowText: q.AllowText, Question: q.Question, Options: opts, Recommended: q.Recommended + 1,
		WidenPaths: q.WidenPaths, TaskRevision: q.TaskRevision, AskedAt: q.AskedAt}
}

func holdDTO(h model.Hold) wire.Hold {
	return wire.Hold{ID: h.ID, Project: h.Project, Kind: string(h.Kind), Reason: h.Reason, FixTask: string(h.FixTask),
		CreatedAt: h.CreatedAt}
}

// eventDTO is the wire form of ev; a gate verdict's detail is its verdict line (SCENARIOS UI-11).
func eventDTO(ev model.Event) wire.Event {
	return wire.Event{Seq: ev.Seq, Type: string(ev.Type), Project: ev.Project, TaskID: string(ev.TaskID),
		RunID: string(ev.RunID), At: ev.At, Detail: verdictLine(ev), Actor: ev.Actor}
}

// workerDecisions reads the newest DecisionLimit worker decisions and every open one, with the count of all; a
// daemon without the review has none.
func workerDecisions(ctx context.Context, s *Server) ([]wire.Decision, int, error) {
	out := []wire.Decision{}
	if s.cfg.Decisions == nil {
		return out, 0, nil
	}
	ds, total, err := s.cfg.Decisions.RecentDecisions(ctx, DecisionLimit)
	if err != nil {
		return nil, 0, fmt.Errorf("read worker decisions: %w", err)
	}
	for _, d := range ds {
		out = append(out, decisionDTO(d))
	}
	return out, total, nil
}

// pendingTasks lists the merged, undeployed tasks of rec with the runs of each that are not over; the task may
// be done, so its runs are read apart from the open tasks' (SCENARIOS DP-16).
func pendingTasks(ctx context.Context, src Source, rec deploy.State) ([]wire.PendingTask, error) {
	out := []wire.PendingTask{}
	ids := make([]model.TaskID, 0, len(rec.Pending))
	for _, p := range rec.Pending {
		ids = append(ids, model.TaskID(p.Task))
	}
	runs, err := src.RunsOf(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read runs of the pending merged tasks: %w", err)
	}
	for _, p := range rec.Pending {
		live := []string{}
		for _, r := range runs[model.TaskID(p.Task)] {
			if !r.State.Terminal() {
				live = append(live, string(r.ID))
			}
		}
		out = append(out, wire.PendingTask{Task: p.Task, Commit: p.Commit, LiveRuns: live})
	}
	return out, nil
}
