package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	// RunawayRepeats is how many consecutive runs of a task with the same lead park it instead of a new run (AW-40).
	RunawayRepeats = 2
	// RunawayDetail leads the detail of a task parked on a repeated lead.
	RunawayDetail = "runaway: "
)

// leadKinds are the question kinds a worker asks in a run; an answer to them never ends the run.
var leadKinds = []model.QuestionKind{model.QuestionTool, model.QuestionTranscript, model.QuestionDialog}

// normalizeLead folds case and whitespace so a reworded layout of one question compares equal.
func normalizeLead(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// runLead is what run asked or blocked on, normalized; empty when it did neither.
func runLead(run model.Run, qs []model.OwnerQuestion) string {
	for _, q := range qs {
		if q.RunID == run.ID && slices.Contains(leadKinds, q.Kind) {
			return normalizeLead(q.Question)
		}
	}
	if r := run.Result; r != nil && r.Kind == model.ResultBlocked {
		return normalizeLead(r.Text)
	}
	return ""
}

// repeatedLead returns the lead the last RunawayRepeats runs of a task share, and whether they do. Runs up to the
// last one the owner already saw in a runaway question do not count.
func repeatedLead(runs []model.Run, qs []model.OwnerQuestion) (string, bool) {
	seen := 0
	for _, q := range qs {
		if q.Kind != model.QuestionStuck || q.RunID == "" {
			continue
		}
		for _, r := range runs {
			if r.ID == q.RunID {
				seen = max(seen, r.Number)
			}
		}
	}
	runs = slices.DeleteFunc(slices.Clone(runs), func(r model.Run) bool { return r.Number <= seen })
	if len(runs) < RunawayRepeats {
		return "", false
	}
	tail := runs[len(runs)-RunawayRepeats:]
	lead := runLead(tail[0], qs)
	for _, r := range tail {
		if runLead(r, qs) != lead {
			return "", false
		}
	}
	return lead, lead != ""
}

// runaway reads whether the task's runs, ending with last, repeat one lead (SCENARIOS AW-40).
func (s *Scheduler) runaway(ctx context.Context, id model.TaskID) (string, bool, error) {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return "", false, fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	qs, err := s.d.Store.TaskQuestions(ctx, id)
	if err != nil {
		return "", false, fmt.Errorf("sched: read the questions of %s: %w", id, err)
	}
	lead, ok := repeatedLead(runs, qs)
	return lead, ok, nil
}

// parkRunaway pauses the task and asks the owner once, in one transaction: cancel it or redirect it with text.
func (s *Scheduler) parkRunaway(ctx context.Context, p config.Project, run model.Run, lead string) error {
	run.Worker.Pane = "" // a run that already ended has no pane to close
	if live, err := s.d.Store.Run(ctx, run.ID); err == nil && !live.State.Terminal() {
		run.Worker.Pane = live.Worker.Pane
	}
	text := fmt.Sprintf("%s: task %s is parked: its last %d runs all hit %q. Cancel it, or redirect it with text "+
		"for a new run.", p.Name, run.TaskID, RunawayRepeats, lead)
	_, err := s.toOwnerWith(ctx, p, run, model.TaskPaused, func(ctx context.Context, tx *store.Tx) (string, error) {
		opts, err := owner.RunawayOptions(ctx, tx, run.TaskID)
		if err != nil {
			return "", err
		}
		_, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: run.TaskID, RunID: run.ID, Kind: model.QuestionStuck,
			AllowText: true, Question: text, Options: opts, Recommended: owner.RunawayRecommended})
		return fmt.Sprintf("%s%d runs in a row hit %q", RunawayDetail, RunawayRepeats, lead), err
	})
	return err
}
