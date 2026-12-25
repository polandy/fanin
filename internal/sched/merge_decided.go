package sched

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// configPrint is the fingerprint of project config p on the host of task; any changed key gives another one.
func configPrint(p config.Project, task model.Task) (string, error) {
	raw, err := json.Marshal(OnTaskHost(p, task))
	if err != nil {
		return "", fmt.Errorf("sched: fingerprint the config of project %s: %w", p.Name, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// approval is what merge j is approved with when it joins the line: the config and the head of the verdict or the go that
// starts it now, and whether that is a go for the head. A go before any verdict is for the head the gate read last.
// takeTurn stores it once, so nothing that happens while j waits changes it (SCENARIOS MG-50).
func (s *MergeQueue) approval(ctx context.Context, j mergeJob) (a model.MergeApproval, err error) {
	id := j.run.TaskID
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return a, fmt.Errorf("sched: read task %s for the config of its merge: %w", id, err)
	}
	if a.Config, err = configPrint(j.p, task); err != nil {
		return a, err
	}
	a.Go = s.goHead[id] != ""
	if a.Head = cmp.Or(s.goHead[id], s.readyHead[id], s.host.gatedHead(id)); a.Head != "" {
		return a, nil
	}
	rec, _, err := s.d.Store.GateRecord(ctx, id)
	if err != nil {
		return a, fmt.Errorf("sched: read the gated head of %s for its merge: %w", id, err)
	}
	a.Head = rec.Reading.Head
	return a, nil
}

// bindApproval binds merge j to what it was approved with and gives it the present project config. It marks j outdated
// when the config differs or is unknown, or when the go it was approved with ended (SCENARIOS MG-50).
func (s *MergeQueue) bindApproval(ctx context.Context, j *mergeJob) error {
	id := j.run.TaskID
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s for the config of its merge: %w", id, err)
	}
	if p, ok := s.host.project(j.p.Name); ok {
		j.p = OnTaskHost(p, task)
	}
	now, err := configPrint(j.p, task)
	if err != nil {
		return err
	}
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the merge line for the approval of %s: %w", id, err)
	}
	var was model.MergeApproval
	if i := slices.IndexFunc(turns, func(t model.MergeTurn) bool { return t.TaskID == id }); i >= 0 {
		was = turns[i].Approved
	}
	j.approvedHead, j.goHead = was.Head, s.goHead[id]
	j.outdated = was.Config != now || was.Go && j.goHead != was.Head
	return nil
}

// approvedOther reports whether the merge line has task id approved for another head than head (SCENARIOS MG-50).
func (s *MergeQueue) approvedOther(ctx context.Context, id model.TaskID, head string) (bool, error) {
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return false, fmt.Errorf("sched: read the merge line for the go of %s: %w", id, err)
	}
	return slices.ContainsFunc(turns, func(t model.MergeTurn) bool {
		return t.TaskID == id && t.Approved.Head != "" && t.Approved.Head != head
	}), nil
}

// approvalEnded is why the go of a merge that is decided anew ends.
const approvalEnded goEnd = "the head or the project config changed since the merge was approved"

// decideAnew ends merge j, whose approval no longer holds, and its go with a normal gate turn under the present config.
// The task stays in line (SCENARIOS MG-50).
func (s *MergeQueue) decideAnew(ctx context.Context, j mergeJob) error {
	id := j.run.TaskID
	s.logFor(j.p.Name, id, j.run.ID).InfoContext(ctx, "sched: head or project config changed since the merge was approved; "+
		"the gate decides anew", "pr", j.ref(), "config_changed", j.outdated)
	if err := s.host.endGo(ctx, j.p, j.run, "", approvalEnded); err != nil {
		return err
	}
	delete(s.goAgain, id)
	return s.host.gateTurn(ctx, j.p, j.run, j.pr)
}
