package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/palette"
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
			tag := snapshotETag(seq)
			if matchesETag(r, tag) {
				writeNotModified(w, tag)
				return
			}
			snap, err := buildSnapshot(s, r, seq)
			if err != nil {
				s.Logger().ErrorContext(r.Context(), "api: snapshot", "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
				return
			}
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", "no-cache")
			WriteJSON(w, http.StatusOK, snap)
		})
	}})
}

// snapshotETag names the snapshot at seq; the build is part of it, so a new build never answers 304 to an old page.
func snapshotETag(seq int64) string {
	return `"` + version.CommitID() + "-" + strconv.FormatInt(seq, 10) + `"`
}

func buildSnapshot(s *Server, r *http.Request, seq int64) (wire.Snapshot, error) {
	ctx, src := r.Context(), s.Source()
	tasks, err := src.OpenTasks(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read tasks: %w", err)
	}
	questions, err := src.OpenQuestions(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read questions: %w", err)
	}
	done, err := src.DoneTasks(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read done tasks: %w", err)
	}
	holds, err := src.AllHolds(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read holds: %w", err)
	}
	locks, err := src.Locks(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read locks: %w", err)
	}
	latest, err := src.LatestEvents(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read latest events: %w", err)
	}
	totals, err := src.TokenTotals(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read token totals: %w", err)
	}
	paused, err := src.PausedProjects(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read the project pause flags: %w", err)
	}
	decisions, err := workerDecisions(ctx, s)
	if err != nil {
		return wire.Snapshot{}, err
	}
	snap := wire.Snapshot{
		WorkerDecisions: decisions,
		Version:         version.Version,
		Commit:          version.CommitID(),
		Tasks:           []wire.Task{}, Runs: []wire.Run{}, Questions: []wire.Question{}, Holds: []wire.Hold{},
		Locks: []wire.Lock{}, Latest: []wire.Event{}, Board: []wire.BoardProject{}, Hosts: []wire.Host{},
		MergedToday: []wire.MergedTask{}, Tokens: []wire.TokenTotal{}, ProjectInfo: []wire.ProjectInfo{}, LastSeq: seq,
		Leases: []wire.Lease{}, Drain: wire.Drain{Draining: s.cfg.Drain.On(), Verifying: s.cfg.Drain.Verifying()},
	}
	leases, err := src.Leases(ctx)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read leases: %w", err)
	}
	for _, l := range leases {
		snap.Leases = append(snap.Leases, wire.Lease{Project: l.Project, TaskID: string(l.TaskID), Kind: string(l.Kind),
			Subject: l.Subject, TakenAt: l.TakenAt, ExpiresAt: l.ExpiresAt})
	}
	if s.cfg.StateDir != "" {
		rec, err := deploy.Read(s.cfg.StateDir)
		if err != nil {
			return wire.Snapshot{}, err
		}
		snap.Deploy = &wire.Deploy{Running: snap.Commit, Merged: rec.Merged, Deployed: rec.Deployed,
			Behind: deploy.Behind(snap.Commit, rec)}
	}
	projects := map[string]bool{}
	// used counts the unfinished runs per worker host (SCENARIOS UI-9).
	used := map[string]int{}
	// live are the holders a lock may name and still be held: open tasks and their unfinished runs.
	live := map[string]bool{}
	// unparsed are the waiting reasons of the tasks whose latest gate verdict could not be read.
	unparsed := map[string]string{}
	// open are the PRs the started, unmerged tasks of each project hold open (SCENARIOS CH-8).
	open := map[string][]model.OpenPR{}
	// slots counts the runs that hold a slot of max_parallel per project (SCENARIOS CH-9).
	slots := map[string]int{}
	started := map[model.TaskID]bool{}
	ids := make([]model.TaskID, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	runsByTask, err := src.RunsOf(ctx, ids)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("read runs of the open tasks: %w", err)
	}
	nudges, err := src.NudgeCountsOf(ctx, ids)
	if err != nil {
		return wire.Snapshot{}, fmt.Errorf("count the nudges of the open tasks: %w", err)
	}
	for _, t := range tasks {
		dto := taskDTO(t)
		s.resolveAfter(ctx, t, &dto)
		reason, err := s.withVerdict(ctx, t, &dto)
		if err != nil {
			return wire.Snapshot{}, err
		}
		if reason != "" {
			unparsed[dto.ID] = reason
		}
		snap.Tasks = append(snap.Tasks, dto)
		projects[t.Project] = true
		live[string(t.ID)] = true
		runs := runsByTask[t.ID]
		if o, ok := model.HeldPR(t, runs); ok {
			open[t.Project] = append(open[t.Project], o)
		}
		started[t.ID] = len(runs) > 0
		if n := len(runs); n > 0 && model.HoldsSlot(t, runs[n-1]) {
			slots[t.Project]++
		}
		for _, run := range runs {
			rd := runDTO(run, t, s.cfg.Kinds)
			rd.Nudges = nudges[run.ID]
			snap.Runs = append(snap.Runs, rd)
			if !run.State.Terminal() {
				live[string(run.ID)] = true
				if run.Worker.Host != "" {
					used[run.Worker.Host]++
				}
			}
		}
	}
	for _, q := range questions {
		snap.Questions = append(snap.Questions, questionDTO(q))
		projects[q.Project] = true
	}
	for _, h := range holds {
		snap.Holds = append(snap.Holds, holdDTO(h))
		projects[h.Project] = true
	}
	now := s.Clock().Now()
	for _, l := range locks {
		snap.Locks = append(snap.Locks, wire.Lock{Project: l.Project, Holder: l.Holder, AcquiredAt: l.AcquiredAt,
			ExpiresAt: l.ExpiresAt, Stale: l.Expired(now) || !live[l.Holder]})
		projects[l.Project] = true
	}
	for _, ev := range latest {
		snap.Latest = append(snap.Latest, eventDTO(ev))
		if ev.Project != "" {
			projects[ev.Project] = true
		}
	}
	for _, g := range totals {
		snap.Tokens = append(snap.Tokens, tokenDTO(g))
	}
	if snap.TaskTokens, err = taskTokens(ctx, src); err != nil {
		return wire.Snapshot{}, err
	}
	snap.Projects = projectOrder(s.Projects(), projects)
	lane := classify(tasks, holds, open)
	for _, p := range snap.Projects {
		info := projectInfo(p, slices.Contains(paused, p), s.cfg.ProjectInfo)
		info.SlotsUsed = slots[p]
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
	setWaiting(&snap, waitFacts{tasks: tasks, done: done, skips: pileUps(tasks, holds, open, snap.ProjectInfo, true),
		questions: questions, started: started})
	snap.Board, err = buildBoard(ctx, src, snap, done, unparsed, pileUps(tasks, holds, open, snap.ProjectInfo, false))
	if err != nil {
		return wire.Snapshot{}, err
	}
	for i := range snap.ProjectInfo {
		snap.ProjectInfo[i].SlotsNote = slotsNote(snap.ProjectInfo[i], snap.Tasks)
	}
	setStages(&snap)
	snap.MergedToday = mergedToday(done, now)
	if s.cfg.Fleet != nil {
		hosts, err := s.cfg.Fleet.Hosts(ctx)
		if err != nil {
			return wire.Snapshot{}, fmt.Errorf("read hosts: %w", err)
		}
		snap.Hosts = s.hostLoad(hostsDTO(hosts), used, now)
	}
	return snap, nil
}

// pileUps returns why each queued task waits: behind its project's active PR or at its parked ceiling (SCENARIOS CH-8),
// and with withHolds behind a hold that stops dispatch (SCENARIOS UI-R15).
func pileUps(tasks []model.Task, holds []model.Hold, open map[string][]model.OpenPR,
	info []wire.ProjectInfo, withHolds bool) map[string]model.Skip {
	fixes := map[model.TaskID]bool{}
	state := map[model.TaskID]model.Task{}
	for _, t := range tasks {
		state[t.ID] = t
		fixes[t.ID] = t.FixLane
	}
	limits := map[string]model.Limits{}
	for _, p := range info {
		limits[p.Name] = model.Limits{Active: cmp.Or(p.MaxActivePRs, model.DefaultMaxActivePRs),
			Parked: cmp.Or(p.MaxParkedPRs, model.DefaultMaxParkedPRs)}
	}
	classified := classify(tasks, holds, open)
	out := map[string]model.Skip{}
	for _, t := range tasks {
		if t.State != model.TaskQueued {
			continue
		}
		lim, ok := limits[t.Project]
		if !ok {
			lim = model.Limits{Active: model.DefaultMaxActivePRs, Parked: model.DefaultMaxParkedPRs}
		}
		in := model.LivenessInput{Ready: []model.Task{t}, Open: classified[t.Project], Limits: lim, FixLane: fixes,
			Tasks: tasks, Asked: true}
		for _, h := range holds {
			if withHolds && h.Project == t.Project {
				in.Holds = append(in.Holds, h)
			}
		}
		if sk := model.Evaluate(in).Skips; len(sk) > 0 {
			out[string(t.ID)] = sk[0]
		}
	}
	return out
}

// classify gives each open PR the class of its task (SCENARIOS CH-8).
func classify(tasks []model.Task, holds []model.Hold, open map[string][]model.OpenPR) map[string][]model.OpenPR {
	state := map[model.TaskID]model.Task{}
	for _, t := range tasks {
		state[t.ID] = t
	}
	out := map[string][]model.OpenPR{}
	for project, prs := range open {
		for _, o := range prs {
			t := state[o.Task]
			o.Class = model.ClassOf(t.State, t.State == model.TaskGating && mergeHeld(holds, project, t.ID))
			out[project] = append(out[project], o)
		}
	}
	return out
}

// mergeHeld reports whether an active hold of project stops the merge of task: any merge or stop hold, and a ci hold
// unless task is its fix task.
func mergeHeld(holds []model.Hold, project string, task model.TaskID) bool {
	return slices.ContainsFunc(holds, func(h model.Hold) bool {
		return h.Project == project && (h.Kind != model.HoldCI || h.FixTask != task)
	})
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

// projectInfo is the info entry of project; resolve may be nil. A resolve error keeps the entry with the error.
func projectInfo(project string, paused bool, resolve ProjectResolver) wire.ProjectInfo {
	info := wire.ProjectInfo{Color: palette.Derived(project), ColorSource: wire.ColorDerived}
	if resolve != nil {
		got, err := resolve(project)
		if err != nil {
			info.Error = err.Error()
		} else {
			info = got
		}
	}
	info.Name, info.Paused = project, paused
	return info
}

func taskDTO(t model.Task) wire.Task {
	after := make([]string, 0, len(t.After))
	for _, id := range t.After {
		after = append(after, string(id))
	}
	return wire.Task{
		ID: string(t.ID), Project: t.Project, Title: t.Title, Prompt: t.Prompt, Shape: string(t.Shape),
		State: string(t.State), OwnerTask: t.OwnerTask, Priority: string(t.Priority), After: after, Model: t.Model(), ModelRule: t.ModelRule, Labels: t.Labels,
		Upgrade: t.Upgrade, FixLane: t.FixLane, Worker: t.WorkerKind, AllowedPaths: t.AllowedPaths, Branch: t.Branch, PR: t.PR, Revision: t.Revision, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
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
	return wire.Question{ID: q.ID, TaskID: string(q.TaskID), RunID: string(q.RunID), Project: q.Project,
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

// workerDecisions reads every recorded worker decision; a daemon without the review has none.
func workerDecisions(ctx context.Context, s *Server) ([]wire.Decision, error) {
	out := []wire.Decision{}
	if s.cfg.Decisions == nil {
		return out, nil
	}
	ds, err := s.cfg.Decisions.Decisions(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("read worker decisions: %w", err)
	}
	for _, d := range ds {
		out = append(out, decisionDTO(d))
	}
	return out, nil
}
