package api

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// boardDoneShown is how many of the newest done tasks the Erledigt section lists.
const boardDoneShown = 4

// boardQueueShown is how many queued tasks the board's queue lists per project (SCENARIOS CH-42).
const boardQueueShown = 5

// boardFailedShown is how many of the newest failed tasks the failed list shows (SCENARIOS UI-8).
const boardFailedShown = 4

// buildBoard derives the ST-2 sections and UI-7, UI-8 stages of each project in snap.Projects from snap, the done tasks of the window and the ids of every done task an open one waits on;
// unparsed holds the waiting reason of each task whose gate verdict could not be read, capped that of each queued
// task behind its project's open PR (SCENARIOS CH-8).
func buildBoard(ctx context.Context, src Source, snap wire.Snapshot, done []model.Task, doneIDs map[model.TaskID]bool,
	unparsed map[string]string, capped map[string]model.Skip) ([]wire.BoardProject, error) {
	open := map[string]string{}
	for _, t := range snap.Tasks {
		open[t.ID] = t.State
	}
	isDone := make(map[string]bool, len(doneIDs))
	for id := range doneIDs {
		isDone[string(id)] = true
	}
	question, goAsked := map[string]string{}, map[string]string{}
	for _, q := range snap.Questions {
		question[q.TaskID] = q.ID
		if q.Kind == string(model.QuestionGated) {
			goAsked[q.TaskID] = q.ID
		}
	}
	// snap.Runs lists each task's runs by number, so the last one wins.
	latest := map[string]wire.Run{}
	for _, r := range snap.Runs {
		latest[r.TaskID] = r
	}
	byProject := make(map[string]*wire.BoardProject, len(snap.Projects))
	out := make([]wire.BoardProject, 0, len(snap.Projects))
	for _, p := range snap.Projects {
		out = append(out, wire.BoardProject{Project: p, Done: wire.BoardDone{Newest: []wire.BoardTask{}},
			Next: []wire.BoardTask{}, Waiting: []wire.BoardTask{}, Ready: []wire.BoardReady{}, Holds: []wire.Hold{},
			Decisions: []wire.BoardTask{}, Running: []wire.BoardRun{}, Gating: []wire.BoardGate{},
			Failed: wire.BoardFailed{Newest: []wire.BoardTask{}}, Backlog: []wire.BoardTask{}, Queue: []wire.QueueTask{}})
	}
	for i := range out {
		byProject[out[i].Project] = &out[i]
	}
	// The batch of a project starts when its oldest open task was created; snap.Tasks is oldest first.
	start := map[string]wire.Task{}
	queued := map[string][]queueEntry{}
	for _, t := range snap.Tasks {
		b := byProject[t.Project]
		if _, ok := start[t.Project]; !ok {
			start[t.Project] = t
		}
		if hasIntakeFinding(t.Warnings) && (t.State == string(model.TaskQueued) || t.State == string(model.TaskBacklog)) {
			b.IntakeWarned++
		}
		bt := wire.BoardTask{ID: t.ID, Title: t.Title, State: t.State, Shape: t.Shape, UpdatedAt: t.UpdatedAt,
			QuestionID: question[t.ID], FixLane: t.FixLane}
		if t.Priority == string(model.PriorityHigh) {
			bt.Priority = t.Priority
		}
		gating := t.State == string(model.TaskGating) || t.State == string(model.TaskPostMerge)
		unread := t.State == string(model.TaskGating) && unparsed[t.ID] != ""
		var g gateRead
		if gating && !unread {
			var err error
			if g, err = readGate(ctx, src, t, latest[t.ID], goAsked[t.ID]); err != nil {
				return nil, err
			}
			g.gate.Priority = bt.Priority
		}
		switch {
		case unread:
			bt.Reason = unparsed[t.ID]
			b.Waiting = append(b.Waiting, bt)
		case g.ready:
			b.Ready = append(b.Ready, g.readyPR)
			b.Gating = append(b.Gating, g.gate)
		case g.step.awaits:
			bt.Reason, bt.QuestionID = g.step.reason, cmp.Or(g.step.question, bt.QuestionID)
			b.Waiting = append(b.Waiting, bt)
			b.Gating = append(b.Gating, g.gate)
		case t.State == string(model.TaskNeedsOwner) || t.State == string(model.TaskPaused) ||
			t.State == string(model.TaskFailed):
			if bt.QuestionID == "" {
				var err error
				if bt.Reason, err = stateDetail(ctx, src, t.ID); err != nil {
					return nil, err
				}
			}
			b.Waiting = append(b.Waiting, bt)
			if t.State == string(model.TaskFailed) {
				if err := addFailed(ctx, src, b, bt); err != nil {
					return nil, err
				}
			}
		case t.State == string(model.TaskBacklog):
			b.Backlog = append(b.Backlog, bt)
		case t.Shape == string(model.ShapeDecision):
			b.Decisions = append(b.Decisions, bt)
		case t.State == string(model.TaskQueued):
			bt.Blocked = slices.ContainsFunc(t.After, func(id string) bool { return open[id] != "" })
			if bt.Blocked {
				bt.WaitKind, bt.WaitOn = string(model.WaitPlanned), strings.Join(openWaits(t.After, open), ", ")
				if t.Waiting != nil && t.Waiting.WaitKind != "" {
					bt.WaitKind = t.Waiting.WaitKind
				}
			}
			if dead := deadWaits(t.After, open, isDone); len(dead) > 0 {
				bt.Blocked, bt.WaitKind, bt.WaitOn = true, string(model.WaitStuck), strings.Join(dead, ", ")
				bt.Reason = waitsOnPrefix + strings.Join(dead, ", ")
				b.Waiting = append(b.Waiting, bt)
				queued[t.Project] = append(queued[t.Project], queueEntry{t, bt.Reason})
				continue
			}
			if sk, ok := capped[t.ID]; ok {
				bt.Blocked, bt.Reason, bt.ReasonClass = true, sk.Detail, string(sk.Class)
				bt.WaitKind, bt.WaitOn = string(sk.WaitClass()), skipWaitOn(sk)
			}
			b.Next = append(b.Next, bt)
			reason := bt.Reason
			if reason == "" {
				if open := openWaits(t.After, open); len(open) > 0 {
					reason = waitsOnPrefix + strings.Join(open, ", ")
				}
			}
			queued[t.Project] = append(queued[t.Project], queueEntry{t, reason})
		case t.State == string(model.TaskRunning):
			b.Running = append(b.Running, runningDTO(bt, t, latest[t.ID]))
		case gating:
			b.Gating = append(b.Gating, g.gate)
		}
	}
	// done is the least recently updated first; the newest few are listed newest first.
	for _, t := range slices.Backward(done) {
		b, ok := byProject[t.Project]
		first, running := start[t.Project]
		if !ok || !running || t.UpdatedAt.Before(first.CreatedAt) {
			continue
		}
		b.Done.Count++
		if len(b.Done.Newest) < boardDoneShown {
			b.Done.Newest = append(b.Done.Newest, wire.BoardTask{ID: string(t.ID), Title: t.Title,
				State: string(t.State), Shape: string(t.Shape), UpdatedAt: t.UpdatedAt})
		}
	}
	for i := range out {
		out[i].Queue = queueTop(queued[out[i].Project])
	}
	for i := range out {
		f := &out[i].Failed
		slices.SortStableFunc(f.Newest, func(a, b wire.BoardTask) int {
			if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		f.Newest = f.Newest[:min(len(f.Newest), boardFailedShown)]
	}
	for _, h := range snap.Holds {
		if b, ok := byProject[h.Project]; ok {
			b.Holds = append(b.Holds, h)
		}
	}
	return out, nil
}

// addFailed counts failed task bt in b's failed list; its reason is its latest state detail.
func addFailed(ctx context.Context, src Source, b *wire.BoardProject, bt wire.BoardTask) error {
	if bt.Reason == "" {
		var err error
		if bt.Reason, err = stateDetail(ctx, src, bt.ID); err != nil {
			return err
		}
	}
	bt.QuestionID = ""
	b.Failed.Count++
	b.Failed.Newest = append(b.Failed.Newest, bt)
	return nil
}

// runningDTO is running task t with its latest run; the run fields stay empty while it has none.
func runningDTO(bt wire.BoardTask, t wire.Task, run wire.Run) wire.BoardRun {
	return wire.BoardRun{ID: bt.ID, Title: bt.Title, Shape: bt.Shape, UpdatedAt: bt.UpdatedAt, Priority: bt.Priority, FixLane: bt.FixLane,
		PR: t.PR, RunID: run.ID, Slot: run.Slot, Host: run.Host, StartedAt: run.StartedAt}
}

// skipWaitOn names the PR a skip waits behind; empty for the skips that wait on no PR.
func skipWaitOn(sk model.Skip) string {
	if sk.Kind == model.SkipActivePR {
		return "PR " + sk.Wait.Label()
	}
	return ""
}

// waitsOnPrefix starts the reason of a queued task stranded behind a failed or canceled one (SCENARIOS OA-14).
const waitsOnPrefix = "waits on "

// deadWaits names each wait in after on a failed task, or on a canceled one: neither open nor done.
func deadWaits(after []string, open map[string]string, done map[string]bool) []string {
	var out []string
	for _, id := range after {
		switch st, ok := open[id]; {
		case st == string(model.TaskFailed):
			out = append(out, string(model.TaskFailed)+" "+id)
		case !ok && !done[id]:
			out = append(out, string(model.TaskCanceled)+" "+id)
		}
	}
	return out
}

// stateDetail returns the detail of the task's latest task_state event, "" when it has none.
func stateDetail(ctx context.Context, src Source, id string) (string, error) {
	events, err := src.Events(ctx, model.TaskID(id))
	if err != nil {
		return "", fmt.Errorf("read events of task %q: %w", id, err)
	}
	for _, e := range slices.Backward(events) {
		if e.Type == model.EventTaskState {
			return e.Detail, nil
		}
	}
	return "", nil
}

// gateRead is the gate of a gating or post_merge task: its board entry, what the owner does next (step) and, while
// its current verdict is ready for the go the owner still owes, its ready PR.
type gateRead struct {
	gate    wire.BoardGate
	readyPR wire.BoardReady
	ready   bool
	step    ownerStep
}

// readGate reads the gate of task t from its events; whether the owner is next is model.AwaitsOwner's answer, asked
// names the task's open gated question (SCENARIOS BR-21).
func readGate(ctx context.Context, src Source, t wire.Task, run wire.Run, asked string) (gateRead, error) {
	events, err := src.Events(ctx, model.TaskID(t.ID))
	if err != nil {
		return gateRead{}, fmt.Errorf("read events of task %q: %w", t.ID, err)
	}
	g := gateOfEvents(t, run, events)
	if g.step, err = ownerStepOf(ctx, src, t, events, asked); err != nil {
		return gateRead{}, err
	}
	g.ready = g.ready && g.step.awaits
	g.readyPR.GateVerdict.Ready = g.ready
	return g, nil
}

// gateOfEvents is task t's gate by its latest verdict (SCENARIOS UI-7, UI-11): ready waits on the go; a go after it,
// a green verdict that merges on its own or post_merge is merging; any other is checking.
func gateOfEvents(t wire.Task, run wire.Run, events []model.Event) gateRead {
	g := gateRead{gate: wire.BoardGate{ID: t.ID, Title: t.Title, State: t.State, Shape: t.Shape, UpdatedAt: t.UpdatedAt,
		PR: t.PR, Stage: wire.GateStageChecking}}
	if g.gate.PR == 0 && run.Result != nil {
		g.gate.PR = run.Result.PR
	}
	wentGo := false
	var started model.Event
	for _, e := range slices.Backward(events) {
		started = firstGateStart(started, e)
		if e.Type == model.EventOwnerGo {
			wentGo = true
		}
		if e.Type != model.EventGateVerdict {
			continue
		}
		g.gate.Verdict = e.Detail
		v, err := model.GateVerdictOf(e)
		if err != nil {
			break
		}
		if verdictStale(e, v, started, started.Seq != 0) {
			g.gate.Verdict = ""
			break
		}
		g.gate.Verdict, g.gate.PR, g.gate.GateVerdict, g.gate.PRURL = v.Line(), v.PR, t.GateVerdict, t.PRURL
		switch {
		case v.Ready && !wentGo:
			g.gate.Stage = wire.GateStageReady
		case v.Ready || v.State == model.VerdictGreen:
			g.gate.Stage = wire.GateStageMerging
		}
		if v.Ready && t.State == string(model.TaskGating) && t.GateVerdict != nil {
			g.readyPR, g.ready = wire.BoardReady{ID: t.ID, Title: t.Title, PR: v.PR, Verdict: v.Summary,
				UpdatedAt: v.At, GateVerdict: *t.GateVerdict, PRURL: t.PRURL}, true
		}
		break
	}
	if t.State == string(model.TaskPostMerge) {
		g.gate.Stage = wire.GateStageMerging
	}
	return g
}

// hostsDTO orders each host's workers: those waiting on the owner first, then managed before owner sessions,
// then by agent name. Hosts keep the fleet's order, and a host without workers lists none (never null).
func hostsDTO(hosts []wire.Host) []wire.Host {
	out := make([]wire.Host, 0, len(hosts))
	for _, h := range hosts {
		workers := slices.Clone(h.Workers)
		if workers == nil {
			workers = []wire.Worker{}
		}
		slices.SortStableFunc(workers, func(a, b wire.Worker) int {
			if a.WaitingOwner != b.WaitingOwner {
				if a.WaitingOwner {
					return -1
				}
				return 1
			}
			if a.Kind != b.Kind {
				if a.Kind == wire.WorkerManaged {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Agent, b.Agent)
		})
		h.Workers = workers
		out = append(out, h)
	}
	return out
}

// queueEntry is a queued task of a project with the reason it cannot start yet.
type queueEntry struct {
	task   wire.Task
	reason string
}

// queueTop lists the first boardQueueShown entries in dispatch order (SCENARIOS CH-42); Position counts from 1.
func queueTop(entries []queueEntry) []wire.QueueTask {
	key := func(e queueEntry) model.Task {
		return model.Task{ID: model.TaskID(e.task.ID), Priority: model.Priority(e.task.Priority), PR: e.task.PR,
			Milestone: model.MilestoneID(e.task.Milestone), OwnerTask: e.task.OwnerTask, FixLaneSeq: e.task.FixLaneSeq,
			Rank: e.task.Rank}
	}
	slices.SortStableFunc(entries, func(a, b queueEntry) int { return model.CompareQueue(key(a), key(b)) })
	out := make([]wire.QueueTask, 0, min(len(entries), boardQueueShown))
	for i, e := range entries[:min(len(entries), boardQueueShown)] {
		out = append(out, wire.QueueTask{ID: e.task.ID, Title: e.task.Title, Priority: e.task.Priority, Position: i + 1,
			Rank: e.task.Rank, Reason: e.reason})
	}
	return out
}

// openWaits names each wait in after that is still open.
func openWaits(after []string, open map[string]string) []string {
	return slices.DeleteFunc(slices.Clone(after), func(id string) bool { return open[id] == "" })
}

// firstGateStart keeps the newest gate_started event of a backward walk: started once set, else e when it is one.
func firstGateStart(started, e model.Event) model.Event {
	if e.Type == model.EventGateStarted && started.Seq == 0 {
		return e
	}
	return started
}

// hasIntakeFinding reports whether ws holds a thin-task finding; the default-scope notice is none (IN-22).
func hasIntakeFinding(ws []wire.IntakeWarning) bool {
	return slices.ContainsFunc(ws, func(w wire.IntakeWarning) bool { return !intake.IsNotice(w.Code) })
}
