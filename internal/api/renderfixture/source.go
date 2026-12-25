package renderfixture

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// source answers the API's reads from the fixture; nothing changes, so Changed never fires.
type source struct {
	f     *Fixture
	never chan struct{}
}

func (s *source) OpenTasks(context.Context) ([]model.Task, error) {
	return slices.Clone(s.f.Tasks), nil
}

// StartNowTasks is empty: no fixture task is started now.
func (s *source) StartNowTasks(context.Context, string) (map[model.TaskID]bool, error) {
	return map[model.TaskID]bool{}, nil
}

// LaneOccupantsByProject reports no recorded lane occupants: the fixture has no lane slots.
func (s *source) LaneOccupantsByProject(context.Context, string) (map[string][]model.TaskID, error) {
	return map[string][]model.TaskID{}, nil
}

// TaskRef is Task: the fixture archives nothing.
func (s *source) TaskRef(ctx context.Context, id model.TaskID) (model.Task, error) {
	return s.Task(ctx, id)
}

// Task finds an open or a done task of the fixture.
func (s *source) Task(_ context.Context, id model.TaskID) (model.Task, error) {
	for _, t := range slices.Concat(s.f.Tasks, s.f.Done) {
		if t.ID == id {
			return t, nil
		}
	}
	return model.Task{}, fmt.Errorf("%w: task %q is not in the fixture", store.ErrNotFound, id)
}

// Milestone finds nothing: no task of the fixture is in a milestone.
func (s *source) Milestone(_ context.Context, id model.MilestoneID) (model.Milestone, error) {
	return model.Milestone{}, fmt.Errorf("%w: milestone %q is not in the fixture", store.ErrNotFound, id)
}

func (s *source) TaskQuestions(_ context.Context, task model.TaskID) ([]model.OwnerQuestion, error) {
	var out []model.OwnerQuestion
	for _, q := range s.f.Questions {
		if q.TaskID == task {
			out = append(out, q)
		}
	}
	return out, nil
}

// DoneSince lists every done task of the fixture: its dates are fixed, so no window applies.
func (s *source) DoneSince(context.Context, time.Time, int) ([]model.Task, int, error) {
	return slices.Clone(s.f.Done), 0, nil
}

func (s *source) DoneIDsOf(_ context.Context, ids []model.TaskID) (map[model.TaskID]bool, error) {
	out := map[model.TaskID]bool{}
	for _, t := range s.f.Done {
		if slices.Contains(ids, t.ID) {
			out[t.ID] = true
		}
	}
	return out, nil
}

func (s *source) LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	return s.LatestEventsOf(ctx, model.EventGateVerdict, ids)
}

// CurrentDeployWait is not found: the fixture deploy waits on nothing.
func (s *source) CurrentDeployWait(context.Context) (model.Event, error) {
	return model.Event{}, store.ErrNotFound
}

// SuspectWaitsOf is empty: no fixture task waits on a fix.
func (s *source) SuspectWaitsOf(context.Context, []model.TaskID) (map[model.TaskID][]string, error) {
	return map[model.TaskID][]string{}, nil
}

func (s *source) GateRecordsOf(_ context.Context, ids []model.TaskID) (map[model.TaskID]model.GateRecord, error) {
	out := map[model.TaskID]model.GateRecord{}
	for _, r := range s.f.GateRecords {
		if slices.Contains(ids, r.TaskID) {
			out[r.TaskID] = r
		}
	}
	return out, nil
}

// MergeTurns is empty: the fixture's green tasks line up by the start of their phase.
func (s *source) MergeTurns(context.Context) ([]model.MergeTurn, error) { return nil, nil }

// CIGreenSpans is empty: the fixture has no CI history, so no gate shows an ETA.
func (s *source) CIGreenSpans(context.Context, string, int) ([]time.Duration, error) { return nil, nil }

func (s *source) LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event,
	error) {
	out := map[model.TaskID]model.Event{}
	for _, id := range ids {
		evs, err := s.Events(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, ev := range slices.Backward(evs) {
			if ev.Type == typ {
				out[id] = ev
				break
			}
		}
	}
	return out, nil
}

func (s *source) Runs(_ context.Context, task model.TaskID) ([]model.Run, error) {
	var out []model.Run
	for _, r := range s.f.Runs {
		if r.TaskID == task {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b model.Run) int { return a.Number - b.Number })
	return out, nil
}

func (s *source) Run(_ context.Context, id model.RunID) (model.Run, error) {
	for _, r := range s.f.Runs {
		if r.ID == id {
			return r, nil
		}
	}
	return model.Run{}, fmt.Errorf("%w: run %q is not in the fixture", store.ErrNotFound, id)
}

func (s *source) EventsFiltered(_ context.Context, q store.EventsQuery) ([]model.Event, error) {
	var out []model.Event
	for _, e := range s.f.Events {
		if e.Seq > q.After && len(out) < q.Limit && (q.Type == "" || e.Type == q.Type) &&
			(q.Task == "" || e.TaskID == q.Task) && (q.Project == "" || e.Project == q.Project) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *source) OpenQuestions(context.Context) ([]model.OwnerQuestion, error) {
	return slices.Clone(s.f.Questions), nil
}

// Confirmations lists the fixture's confirmations with status; a pending one past its expiry counts as expired.
func (s *source) Confirmations(_ context.Context, status model.ConfirmStatus) ([]model.Confirmation, error) {
	now := s.f.clock.Now()
	var out []model.Confirmation
	for _, c := range s.f.Confirmations {
		st := c.Status
		if st == model.ConfirmPending && !now.Before(c.ExpiresAt) {
			st = model.ConfirmExpired
		}
		if st == status {
			c.Status = st
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *source) Question(_ context.Context, id string) (model.OwnerQuestion, error) {
	for _, q := range s.f.Questions {
		if q.ID == id {
			return q, nil
		}
	}
	return model.OwnerQuestion{}, fmt.Errorf("%w: question %q is not in the fixture", store.ErrNotFound, id)
}

func (s *source) AllHolds(context.Context) ([]model.Hold, error) { return slices.Clone(s.f.Holds), nil }

func (s *source) Locks(context.Context) ([]model.Lock, error) { return slices.Clone(s.f.Locks), nil }

// LatestEvents returns the newest event of each project, by project.
func (s *source) LatestEvents(context.Context) ([]model.Event, error) {
	newest := map[string]model.Event{}
	for _, e := range s.f.Events {
		if cur, ok := newest[e.Project]; !ok || e.Seq > cur.Seq {
			newest[e.Project] = e
		}
	}
	out := make([]model.Event, 0, len(newest))
	for _, e := range newest {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b model.Event) int { return strings.Compare(a.Project, b.Project) })
	return out, nil
}

func (s *source) Events(_ context.Context, task model.TaskID) ([]model.Event, error) {
	var out []model.Event
	for _, e := range s.f.Events {
		if e.TaskID == task {
			out = append(out, e)
		}
	}
	return out, nil
}

// EndedTasks pages the fixture's ended tasks of q.State, newest first by (state_since, id).
func (s *source) EndedTasks(_ context.Context, q store.EndedTasksQuery) ([]model.Task, error) {
	var out []model.Task
	for _, t := range slices.Concat(s.f.Tasks, s.f.Done) {
		if t.State != q.State || (q.Project != "" && t.Project != q.Project) {
			continue
		}
		if b := q.Before; b != nil && !t.StateSince.Before(b.FinishedAt) && (!t.StateSince.Equal(b.FinishedAt) || t.ID >= b.ID) {
			continue
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b model.Task) int {
		if c := b.StateSince.Compare(a.StateSince); c != 0 {
			return c
		}
		return strings.Compare(string(b.ID), string(a.ID))
	})
	return out[:min(len(out), q.Limit)], nil
}

// LastTaskEvents returns the newest limit events of task, in append order.
func (s *source) LastTaskEvents(ctx context.Context, task model.TaskID, limit int) ([]model.Event, error) {
	all, err := s.Events(ctx, task)
	return all[max(0, len(all)-limit):], err
}

// TaskEventsOfType returns the events of type typ of task, in append order.
func (s *source) TaskEventsOfType(ctx context.Context, task model.TaskID, typ model.EventType) ([]model.Event, error) {
	all, err := s.Events(ctx, task)
	return slices.DeleteFunc(all, func(e model.Event) bool { return e.Type != typ }), err
}

func (s *source) TaskEdits(_ context.Context, task model.TaskID) ([]model.TaskEdit, error) {
	var out []model.TaskEdit
	for _, e := range s.f.Edits {
		if e.TaskID == task {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *source) NudgeCounts(_ context.Context, task model.TaskID) (map[model.RunID]map[string]int, error) {
	out := map[model.RunID]map[string]int{}
	for _, e := range s.f.Events {
		if e.TaskID == task && e.Type == model.EventWorkerNudged {
			if out[e.RunID] == nil {
				out[e.RunID] = map[string]int{}
			}
			out[e.RunID][e.Detail]++
		}
	}
	return out, nil
}

func (s *source) EventsAfter(_ context.Context, seq int64, limit int) ([]model.Event, error) {
	var out []model.Event
	for _, e := range s.f.Events {
		if e.Seq > seq && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *source) TaskEventsAfter(_ context.Context, task model.TaskID, seq int64, limit int) ([]model.Event, error) {
	var out []model.Event
	for _, e := range s.f.Events {
		if e.TaskID == task && e.Seq > seq && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

// PrunedEvents answers no prune mark: the fixture holds every event.
func (s *source) PrunedEvents(context.Context, model.TaskID) (store.PrunedMark, bool, error) {
	return store.PrunedMark{}, false, nil
}

func (s *source) RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error) {
	out := map[model.TaskID][]model.Run{}
	for _, id := range ids {
		runs, err := s.Runs(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(runs) > 0 {
			out[id] = runs
		}
	}
	return out, nil
}

func (s *source) NudgeCountsOf(ctx context.Context, ids []model.TaskID) (map[model.RunID]map[string]int, error) {
	out := map[model.RunID]map[string]int{}
	for _, id := range ids {
		counts, err := s.NudgeCounts(ctx, id)
		if err != nil {
			return nil, err
		}
		for run, byName := range counts {
			out[run] = byName
		}
	}
	return out, nil
}

// Leases answers none: the fixture renders no activity in flight.
func (s *source) Leases(context.Context) ([]store.Lease, error) { return nil, nil }

// ArmedTimers answers none: the fixture renders no armed timer.
func (s *source) ArmedTimers(context.Context) ([]store.Timer, error) { return nil, nil }

func (s *source) LastEventSeq(context.Context) (int64, error) {
	if len(s.f.Events) == 0 {
		return 0, nil
	}
	return s.f.Events[len(s.f.Events)-1].Seq, nil
}

func (s *source) Changed() <-chan struct{} { return s.never }

// WriteCount is 0: the fixture never writes.
func (s *source) WriteCount() uint64 { return 0 }

// fleet answers the hosts view with the fixture's hosts.
type fleet []wire.Host

func (f fleet) Hosts(context.Context) ([]wire.Host, error) { return slices.Clone(f), nil }

func (s *source) TokenTotals(context.Context) ([]model.TokenTotal, error) { return nil, nil }

func (s *source) TaskTokens(context.Context, int) ([]model.TaskTokens, error) { return nil, nil }

func (s *source) Pauses(context.Context) ([]store.Pause, error) {
	var out []store.Pause
	for _, p := range s.f.ProjectInfo {
		if p.Paused {
			pause := store.Pause{Project: p.Name}
			out = append(out, pause)
		}
	}
	return out, nil
}

func (s *source) DeployDrain(context.Context) (store.DeployDrain, bool, error) {
	return store.DeployDrain{}, false, nil
}

func (s *source) TaskFile(_ context.Context, id model.TaskID) (model.TaskFile, error) {
	return model.TaskFile{}, fmt.Errorf("%w: result file of task %q", store.ErrNotFound, id)
}

// The fixture records no verify runs.
func (s *source) VerifyRunsByProject(context.Context, string, int) ([]model.VerifyRun, error) {
	return nil, nil
}

func (s *source) VerifyRunsByTask(context.Context, model.TaskID, int) ([]model.VerifyRun, error) {
	return nil, nil
}

func (s *source) VerifyRunsByFeature(context.Context, string, string, int) ([]model.VerifyRun, error) {
	return nil, nil
}

func (s *source) VerifyRunsByRun(context.Context, model.RunID, int) ([]model.VerifyRun, error) {
	return nil, nil
}

func (s *source) TaskAttachments(context.Context, model.TaskID) ([]model.TaskAttachment, error) {
	return nil, nil
}

func (s *source) TaskAttachment(_ context.Context, id model.TaskID, name string) (model.TaskAttachment, error) {
	return model.TaskAttachment{}, fmt.Errorf("%w: attachment %q of task %q", store.ErrNotFound, name, id)
}

// RunProgress finds no progress record: the fixture's notes are progress events.
func (s *source) RunProgress(context.Context, model.RunID) (store.RunProgress, bool, error) {
	return store.RunProgress{}, false, nil
}
