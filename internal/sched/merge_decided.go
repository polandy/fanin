package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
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

// recordConfig stores the config merge j was decided with in the merge line, so a restart knows it too.
func (s *MergeQueue) recordConfig(ctx context.Context, tx *store.Tx, j mergeJob) error {
	task, err := tx.Task(ctx, j.run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s for the config of its merge: %w", j.run.TaskID, err)
	}
	print, err := configPrint(j.p, task)
	if err != nil {
		return err
	}
	return tx.DecideMergeTurn(ctx, j.run.TaskID, print)
}

// bindConfig gives merge j the present project config and marks it outdated when the merge was decided with another or
// an unknown one (SCENARIOS MG-50).
func (s *MergeQueue) bindConfig(ctx context.Context, j *mergeJob) error {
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
		return fmt.Errorf("sched: read the merge line for the config of %s: %w", id, err)
	}
	i := slices.IndexFunc(turns, func(t model.MergeTurn) bool { return t.TaskID == id })
	j.outdated = i < 0 || turns[i].Config != now
	return nil
}

// decideAnew ends merge j, which was decided for another head or config, with a normal gate turn under the present
// config. The task stays in line; only a go bound to a head stands, and the gate judges it (SCENARIOS MG-50).
func (s *MergeQueue) decideAnew(ctx context.Context, j mergeJob) error {
	id := j.run.TaskID
	s.logFor(j.p.Name, id, j.run.ID).InfoContext(ctx, "sched: head or project config changed since the merge was decided; "+
		"the gate decides anew", "pr", j.ref(), "config_changed", j.outdated)
	s.standGo(id)
	return s.host.gateTurn(ctx, j.p, j.run, j.pr)
}
