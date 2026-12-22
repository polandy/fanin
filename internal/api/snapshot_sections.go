package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

// Snapshot bounds: done tasks finished within DefaultDoneSince (overridden by ?done_since=), at most DoneLimit of them.
const (
	DefaultDoneSince = 7 * 24 * time.Hour
	DoneLimit        = 200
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
	confirms    []model.Confirmation
	done        []model.Task
	doneIDs     map[model.TaskID]bool
	hooks       map[model.TaskID]model.HookOutcome
	doneOmitted int
	holds       []model.Hold
	locks       []model.Lock
	latest      []model.Event
	pauses      []store.Pause
	runs        map[model.TaskID][]model.Run
	nudges      map[model.RunID]map[string]int
	verdicts    map[model.TaskID]model.Event
	// states is the newest task_state event of each open task (SCENARIOS CH-77).
	states map[model.TaskID]model.Event
	// suspects are the tests whose fix each open task waits on (SCENARIOS CH-77).
	suspects map[model.TaskID][]string
	triages  map[model.TaskID]model.Event
	// gateStarts is the newest gate_started event of each open task.
	gateStarts map[model.TaskID]model.Event
	// fixBlocked and fixAdmitted are the newest fix_blocked and fix_admitted event of each open lane task.
	fixBlocked, fixAdmitted map[model.TaskID]model.Event
	// laneOccupants are the recorded fix lane occupants of each project (SCENARIOS FX-4).
	laneOccupants map[string][]model.TaskID
	// overBudget is the newest token_over_budget event of each open task (SCENARIOS AW-61).
	overBudget map[model.TaskID]model.Event
	// undriven and driven are the newest undriven and driven events of each open task (SCENARIOS WD-30).
	undriven, driven map[model.TaskID]model.Event
	// gates is the stored gate record of each open task that has one (SCENARIOS GH-84).
	gates map[model.TaskID]model.GateRecord
	// startNow are the open tasks the owner starts now (SCENARIOS OA-95).
	startNow map[model.TaskID]bool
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
	// holding are the started tasks with a live run and no PR, which hold a serial project (SCENARIOS CH-58).
	holding map[string][]model.OpenPR
	// slots counts the runs that hold a slot of max_parallel per project (SCENARIOS CH-9).
	slots map[string]int
}

// newSnapshot is an empty snapshot whose lists encode as [], never null.
func newSnapshot(s *Server, seq int64) wire.Snapshot {
	snap := wire.Snapshot{
		Version: version.Version,
		Commit:  version.CommitID(),
		Tasks:   []wire.Task{}, Runs: []wire.Run{}, Questions: []wire.Question{}, Confirmations: []wire.Confirmation{}, Holds: []wire.Hold{}, WorkerDecisions: []wire.Decision{},
		Locks: []wire.Lock{}, Latest: []wire.Event{}, Board: []wire.BoardProject{}, Hosts: []wire.Host{},
		MergedToday: []wire.MergedTask{}, Tokens: []wire.TokenTotal{}, ProjectInfo: []wire.ProjectInfo{}, LastSeq: seq,
		Leases: []wire.Lease{}, Milestones: []wire.Milestone{},
		Drain:  wire.Drain{Draining: s.cfg.Drain.On(), Verifying: s.cfg.Drain.Verifying()},
		Stream: streamInfo(),
	}
	snap.ForgeLimits = []wire.ForgeLimit{}
	if s.cfg.ForgeLimits != nil {
		snap.ForgeLimits = append(snap.ForgeLimits, s.cfg.ForgeLimits()...)
	}
	snap.ModelLimits = []wire.ModelLimit{}
	if s.cfg.ModelLimits != nil {
		snap.ModelLimits = append(snap.ModelLimits, s.cfg.ModelLimits()...)
	}
	return snap
}

// readFacts reads the store sections of the snapshot; the runs, nudges and verdicts of all open tasks take one query each.
func (s *Server) readFacts(ctx context.Context, window time.Duration) (snapFacts, error) {
	src := s.Source()
	var f snapFacts
	var err error
	if f.tasks, f.startNow, err = readOpenTasks(ctx, src); err != nil {
		return f, err
	}
	if f.questions, err = src.OpenQuestions(ctx); err != nil {
		return f, fmt.Errorf("read questions: %w", err)
	}
	if f.confirms, err = src.Confirmations(ctx, model.ConfirmPending); err != nil {
		return f, fmt.Errorf("read the pending confirmations: %w", err)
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
	if err = readParkFacts(ctx, src, ids, &f); err != nil {
		return f, err
	}
	if f.gateStarts, err = src.LatestEventsOf(ctx, model.EventGateStarted, ids); err != nil {
		return f, fmt.Errorf("read the gate starts of the open tasks: %w", err)
	}
	if f.triages, err = src.LatestEventsOf(ctx, model.EventTriaged, ids); err != nil {
		return f, fmt.Errorf("read the triages of the open tasks: %w", err)
	}
	if err = readLaneFacts(ctx, src, ids, &f); err != nil {
		return f, err
	}
	if f.overBudget, err = src.LatestEventsOf(ctx, model.EventTokenOverBudget, ids); err != nil {
		return f, fmt.Errorf("read the token_over_budget events of the open tasks: %w", err)
	}
	if f.undriven, err = src.LatestEventsOf(ctx, model.EventUndriven, ids); err != nil {
		return f, fmt.Errorf("read the undriven events of the open tasks: %w", err)
	}
	if f.driven, err = src.LatestEventsOf(ctx, model.EventDriven, ids); err != nil {
		return f, fmt.Errorf("read the driven events of the open tasks: %w", err)
	}
	if f.gates, err = src.GateRecordsOf(ctx, ids); err != nil {
		return f, fmt.Errorf("read the gate records of the open tasks: %w", err)
	}
	f.doneIDs, f.hooks, err = s.doneWaits(ctx, f)
	return f, err
}

// readParkFacts reads what decides whether a parked task waits on the owner (SCENARIOS CH-77).
func readParkFacts(ctx context.Context, src Source, ids []model.TaskID, f *snapFacts) error {
	var err error
	if f.states, err = src.LatestEventsOf(ctx, model.EventTaskState, ids); err != nil {
		return fmt.Errorf("read the newest states of the open tasks: %w", err)
	}
	if f.suspects, err = src.SuspectWaitsOf(ctx, ids); err != nil {
		return fmt.Errorf("read the suspect waits of the open tasks: %w", err)
	}
	return nil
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
	snap.Deploy = &wire.Deploy{Running: snap.Commit, Merged: rec.Merged, Deployed: rec.Deployed, DeployedAt: rec.DeployedAt,
		Behind: deploy.Behind(snap.Commit, rec), Pending: pending}
	return nil
}

// taskSection lists the open tasks and their runs, without the task text, and indexes what they say about the rest.
func (s *Server) taskSection(ctx context.Context, snap *wire.Snapshot, f snapFacts) (taskIndex, error) {
	idx := taskIndex{projects: map[string]bool{}, used: map[string]int{}, live: map[string]bool{},
		unparsed: map[string]string{}, open: map[string][]model.OpenPR{}, holding: map[string][]model.OpenPR{},
		slots: map[string]int{}}
	for _, t := range f.tasks {
		dto := taskDTO(t)
		dto.Prompt = ""
		s.resolveAfter(ctx, t, &dto)
		if ev, ok := f.verdicts[t.ID]; ok && !s.staleVerdict(ev, f.gateStarts[t.ID]) {
			if reason := s.applyVerdict(ctx, t, &dto, ev); reason != "" {
				idx.unparsed[dto.ID] = reason
			}
		}
		s.withTaskPR(ctx, t, &dto)
		if ev, ok := f.triages[t.ID]; ok {
			dto.Triage = ev.Attrs[model.AttrTriageClass]
		}
		dto.Undriven = undrivenOf(f, t.ID)
		dto.StartNow = f.startNow[t.ID]
		snap.Tasks = append(snap.Tasks, dto)
		idx.projects[t.Project] = true
		idx.live[string(t.ID)] = true
		runs := f.runs[t.ID]
		if o, ok := model.HeldPR(t, runs); ok {
			idx.open[t.Project] = append(idx.open[t.Project], o)
		} else if o, ok := model.HeldOpen(t, runs, true); ok {
			idx.holding[t.Project] = append(idx.holding[t.Project], o)
		}
		snap.Tasks[len(snap.Tasks)-1].Editable = model.EditableState(t.State) && len(runs) == 0
		if n := len(runs); n > 0 && model.HoldsSlot(t, runs[n-1]) {
			idx.slots[t.Project]++
		}
		for _, run := range runs {
			rd := runDTO(run, t, s.cfg.Kinds)
			rd.Nudges = f.nudges[run.ID]
			if ev, ok := f.overBudget[t.ID]; ok && ev.RunID == run.ID {
				rd.Budget.OverBudget = ev.Attrs[model.AttrBudgetLevel]
				rd.Budget.TokenMedian, _ = strconv.ParseInt(ev.Attrs[model.AttrBudgetMedian], 10, 64)
			}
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
	for _, c := range f.confirms {
		snap.Confirmations = append(snap.Confirmations, confirmationDTO(c))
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
	return nil
}

// projectSection derives the per-project info, the waiting reasons, the board, the stages and merged_today.
func (s *Server) projectSection(ctx context.Context, snap *wire.Snapshot, f snapFacts, idx taskIndex) error {
	snap.Projects = projectOrder(s.Projects(), idx.projects)
	lane := classify(f.tasks, f.holds, idx.open, undrivenIDs(f))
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
		info.FixLane = fixLaneOf(f, p)
		snap.ProjectInfo = append(snap.ProjectInfo, info)
	}
	open := serialOpen(idx, snap.ProjectInfo)
	s.markOwnerWaits(ctx, f, open, snap.ProjectInfo)
	setWaiting(snap, waitFacts{tasks: f.tasks, done: f.doneIDs, hooks: f.hooks,
		skips: pileUps(f.tasks, f.holds, open, undrivenIDs(f), snap.ProjectInfo, true), questions: f.questions,
		laneHolders: laneHoldersOf(f.laneOccupants, f.tasks, f.holds)})
	var err error
	snap.Board, err = buildBoard(ctx, s.Source(), *snap, f.done, f.doneIDs, idx.unparsed,
		pileUps(f.tasks, f.holds, open, undrivenIDs(f), snap.ProjectInfo, false))
	if err != nil {
		return err
	}
	if err := s.boardVerify(ctx, snap.Board); err != nil {
		return err
	}
	for i := range snap.ProjectInfo {
		snap.ProjectInfo[i].SlotsNote = slotsNote(snap.ProjectInfo[i], snap.Tasks)
	}
	setStages(snap)
	if err := s.setGates(ctx, snap, f); err != nil {
		return err
	}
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

// QuietEventTypes change nothing a client reads the snapshot again for; every other type is a refresh type (AC-19).
var QuietEventTypes = []model.EventType{model.EventProgress, model.EventTokenUsage}

// streamInfo names the stream's heartbeat, its event types and those that change the snapshot (SCENARIOS AC-19).
func streamInfo() wire.Stream {
	out := wire.Stream{HeartbeatMS: KeepAliveEvery.Milliseconds(), HeartbeatEvent: wire.HeartbeatType,
		EventTypes: make([]string, 0, len(model.AllEventTypes)), RefreshTypes: make([]string, 0, len(model.AllEventTypes))}
	for _, t := range model.AllEventTypes {
		out.EventTypes = append(out.EventTypes, string(t))
		if !slices.Contains(QuietEventTypes, t) {
			out.RefreshTypes = append(out.RefreshTypes, string(t))
		}
	}
	return out
}

// fixLaneOf is the oldest open lane task of project p, with the reason it cannot start while a fix_blocked is newer
// than its last fix_admitted.
func fixLaneOf(f snapFacts, p string) *wire.FixLane {
	var head *model.Task
	for i, t := range f.tasks {
		if t.Project == p && t.FixLane && !t.State.Terminal() && (head == nil || t.FixLaneSeq < head.FixLaneSeq) {
			head = &f.tasks[i]
		}
	}
	if head == nil {
		return nil
	}
	out := &wire.FixLane{Task: string(head.ID), Target: head.Title, Since: head.CreatedAt}
	if b, ok := f.fixBlocked[head.ID]; ok && b.Seq > f.fixAdmitted[head.ID].Seq {
		out.BlockedReason = b.Attrs[model.AttrReason]
	}
	return out
}
