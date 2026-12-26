package api

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// The fragments of a red gate summary (internal/gate/github.go) that name its cause; the verdict has no field for it.
const (
	summaryReviewNotReady = "review: not ready"
	summaryNoReview       = "no review for head"
	summaryNoVerdict      = "review has no verdict"
	summaryConflicting    = "CONFLICTING"
	summaryFailed         = "failed: "
)

// The reasons of a red gate by kind.
const (
	reasonReviewOpen = "Review not ready yet: the reviewer or the worker continues"
	reasonConflict   = "Merge conflict: the worker rebases"
	reasonCIRed      = "CI red: the worker fixes it"
	reasonGateRed    = "Gate red: the worker looks into it"
)

// repairWords say what each repair of an undriven task does (SCENARIOS WD-31).
var repairWords = map[model.UndrivenRepair]string{
	model.RepairTakeReport: "take the report",
	model.RepairRetryGate:  "gate the reported PR again",
	model.RepairResume:     "resume with a fresh run",
}

// repairLine is the command that repairs undriven task id and what repair does.
func repairLine(id string, repair model.UndrivenRepair) string {
	return notify.RepairCommand + id + " (" + repairWords[repair] + ")"
}

// reasonMax cuts a reason to the one line a row shows.
const reasonMax = 120

// setStages gives every open task of snap its stage and attention (SCENARIOS UI-R13). It reads the questions,
// waiting reasons, runs and board that the snapshot already holds, so it runs last.
func setStages(snap *wire.Snapshot) {
	byID := make(map[string]wire.Task, len(snap.Tasks))
	for _, t := range snap.Tasks {
		byID[t.ID] = t
	}
	decisions := map[string]bool{}
	for _, b := range snap.Board {
		for _, d := range b.Decisions {
			decisions[d.ID] = true
		}
	}
	for i := range snap.Tasks {
		t := &snap.Tasks[i]
		t.Attention = attentionOf(*t, snap, byID)
		t.Stage = stageOf(*t, decisions[t.ID], t.Attention)
	}
}

// stageOf is the pipeline column of a task; a task whose attention is the owner's (except a PR waiting for the go,
// which keeps its gate position) or an open decision task is the owner's whatever its state.
func stageOf(t wire.Task, decision bool, a *wire.Attention) string {
	switch model.TaskState(t.State) {
	case model.TaskDone, model.TaskCanceled:
		return wire.StageDone
	case model.TaskNeedsOwner, model.TaskPaused, model.TaskFailed:
		return wire.StageOwner
	}
	if a != nil && a.Owner && a.Kind != wire.AttentionGo {
		return wire.StageOwner
	}
	switch {
	case t.State == string(model.TaskBacklog):
		return wire.StageBacklog
	case decision:
		return wire.StageOwner
	case t.State == string(model.TaskPostMerge):
		return wire.StageMerging
	case t.State == string(model.TaskGating):
		return wire.StageGating
	case t.State == string(model.TaskRunning):
		return wire.StageRunning
	}
	return wire.StageQueued
}

// attentionOf is the first rule that applies to t: a pending go or cancel confirmation, an open question, a failed run, a PR that waits for the go, a
// red gate, the stuck states that need no action of the owner, then a queued task's dead or stalled wait.
func attentionOf(t wire.Task, snap *wire.Snapshot, byID map[string]wire.Task) *wire.Attention {
	for _, c := range slices.Backward(snap.Confirmations) { // the newest pending one is the last of them
		if c.Task == t.ID && c.Status == string(model.ConfirmPending) {
			return &wire.Attention{Kind: wire.AttentionConfirm, Owner: true, Reason: c.Action + " waits for your confirmation " + c.ID}
		}
	}
	if q := newestQuestion(snap.Questions, t.ID); q != nil {
		return &wire.Attention{Kind: wire.AttentionQuestion, Owner: true, Reason: oneLine(q.Question)}
	}
	if u := t.Undriven; u != nil {
		return &wire.Attention{Kind: wire.AttentionUndriven, Owner: true, Repair: u.Repair,
			Reason: "nothing drives it: " + u.Detail + "; repair: " + repairLine(t.ID, model.UndrivenRepair(u.Repair))}
	}
	g := t.GateVerdict
	switch model.TaskState(t.State) {
	case model.TaskFailed:
		return &wire.Attention{Kind: wire.AttentionFailed, Owner: true, Reason: failureReason(t, snap.Runs)}
	case model.TaskGating:
		switch {
		case g != nil && g.Ready:
			return &wire.Attention{Kind: wire.AttentionGo, Owner: true, Reason: oneLine("ready for your go: " + g.Summary)}
		case g != nil && g.State == string(model.VerdictRed):
			kind, reason := gateRedKind(g)
			return &wire.Attention{Kind: kind, Reason: reason}
		}
	case model.TaskPaused:
		return &wire.Attention{Kind: wire.AttentionPaused, Reason: "the task is paused"}
	case model.TaskNeedsOwner:
		return &wire.Attention{Kind: wire.AttentionAsks, Reason: "asks you, but no open question is recorded"}
	case model.TaskQueued:
		return queuedAttention(t, byID)
	}
	return nil
}

// gateRedKind is the attention kind and reason of a red verdict: a conflict, an open review, failed checks, else a plain red gate.
func gateRedKind(g *wire.GateVerdict) (kind, reason string) {
	if g.Reason != "" {
		switch model.GateReason(g.Reason) {
		case model.ReasonConflict:
			return wire.AttentionConflict, reasonConflict
		case model.ReasonReviewNotReady:
			return wire.AttentionReviewOpen, reasonReviewOpen
		case model.ReasonCIRed:
			return wire.AttentionCIRed, reasonCIRed
		}
		return wire.AttentionGateRed, reasonGateRed
	}
	// A verdict recorded before it carried a reason is read by its summary.
	switch {
	case strings.Contains(g.Summary, summaryConflicting):
		return wire.AttentionConflict, reasonConflict
	case strings.Contains(g.Summary, summaryReviewNotReady), strings.Contains(g.Summary, summaryNoReview),
		strings.Contains(g.Summary, summaryNoVerdict):
		return wire.AttentionReviewOpen, reasonReviewOpen
	case strings.Contains(g.Summary, summaryFailed):
		return wire.AttentionCIRed, reasonCIRed
	}
	return wire.AttentionGateRed, reasonGateRed
}

// queuedAttention is the attention of a queued task that waits for a dead task or behind a hold or pause.
func queuedAttention(t wire.Task, byID map[string]wire.Task) *wire.Attention {
	if a := deadWait(t, byID); a != nil {
		return a
	}
	if w := t.Waiting; w != nil && slices.Contains([]string{string(model.WaitHold), string(model.WaitProjectPaused),
		string(model.WaitParkedCeiling)}, w.Kind) {
		return &wire.Attention{Kind: wire.AttentionHeld, Reason: w.Short}
	}
	return nil
}

// deadWait is the attention of a queued task that waits for a failed or canceled task. Only a canceled one is the
// owner's to drop: a failed one is its own item.
func deadWait(t wire.Task, byID map[string]wire.Task) *wire.Attention {
	var dead []string
	owner := false
	for _, id := range t.After {
		up, ok := byID[id]
		if !ok || (up.State != string(model.TaskFailed) && up.State != string(model.TaskCanceled)) {
			continue
		}
		dead = append(dead, id)
		owner = owner || up.State == string(model.TaskCanceled)
	}
	if len(dead) == 0 {
		return nil
	}
	return &wire.Attention{Kind: wire.AttentionDeadWait, Owner: owner, Dead: dead,
		Reason: "waits for " + strings.Join(dead, ", ") + ", which will not finish"}
}

// newestQuestion is the task's newest open question, the one its attention reason shows.
func newestQuestion(qs []wire.Question, task string) *wire.Question {
	var newest *wire.Question
	for i := range qs {
		if qs[i].TaskID == task && (newest == nil || !qs[i].AskedAt.Before(newest.AskedAt)) {
			newest = &qs[i]
		}
	}
	return newest
}

// failureReason is the latest run's result text, else its reason or state.
func failureReason(t wire.Task, runs []wire.Run) string {
	var last *wire.Run
	for i := range runs {
		if runs[i].TaskID == t.ID && (last == nil || runs[i].Number > last.Number) {
			last = &runs[i]
		}
	}
	switch {
	case last == nil:
		return "the run failed"
	case last.Result != nil && last.Result.Text != "":
		return oneLine(last.Result.Text)
	case last.Result != nil && last.Result.Reason != "":
		return last.Result.Reason
	}
	return "run " + strings.ReplaceAll(last.State, "_", " ")
}

// oneLine is the first line of s, cut to reasonMax runes.
func oneLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(line); len(r) > reasonMax {
		return string(r[:reasonMax-1]) + "…"
	}
	return line
}

// mergedToday lists the done tasks last updated on the same day as now, newest first.
func mergedToday(done []model.Task, now time.Time) []wire.MergedTask {
	out := []wire.MergedTask{}
	y, m, d := now.Date()
	for _, t := range done {
		ty, tm, td := t.UpdatedAt.In(now.Location()).Date()
		if ty == y && tm == m && td == d {
			out = append(out, wire.MergedTask{ID: string(t.ID), Project: t.Project, Title: t.Title, MergedAt: t.UpdatedAt})
		}
	}
	slices.SortStableFunc(out, func(a, b wire.MergedTask) int { return b.MergedAt.Compare(a.MergedAt) })
	return out
}

// slotsNote says why a project holds more slots than max_parallel, or "" when it does not.
func slotsNote(info wire.ProjectInfo, tasks []wire.Task) string {
	if info.MaxParallel <= 0 || info.SlotsUsed <= info.MaxParallel {
		return ""
	}
	head := fmt.Sprintf("%d slots in use, limit %d: ", info.SlotsUsed, info.MaxParallel)
	for _, t := range tasks {
		if t.Project == info.Name && t.FixLane && t.State == string(model.TaskRunning) {
			return head + "a fix-lane task passes max_parallel"
		}
	}
	if info.ReturnSlots > 0 && info.SlotsUsed <= info.MaxParallel+info.ReturnSlots {
		return head + fmt.Sprintf("a gate return uses one of the %d return_slots past max_parallel", info.ReturnSlots)
	}
	return head + "max_parallel was lowered below the runs in flight; no new task starts until they end"
}
