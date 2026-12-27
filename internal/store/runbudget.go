package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// SetRunBudget stores what the run has spent so far as the run's running total and queues a budget check for the
// scheduler; it appends no event (SCENARIOS UI-R09).
func (t *Tx) SetRunBudget(ctx context.Context, id model.RunID, b model.Budget) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	if err := t.writeBudget(ctx, id, b); err != nil {
		return err
	}
	return t.queueBudgetCheck(ctx, id, project, run.TaskID)
}

// SetRunCounts stores the run's ladder counts (fix rounds, nudges, stalls, footer waits, compactions) and appends no
// event; the token and context columns stay as SetRunBudget last wrote them.
func (t *Tx) SetRunCounts(ctx context.Context, id model.RunID, b model.Budget) error {
	return t.setRun(ctx, id, "counts", `UPDATE runs SET fix_rounds = ?, review_nudges = ?, stalls = ?,
		footer_waits = ?, continue_nudges = ?, secure_nudges = ?, compactions = ?, compacting = ?, effort = ? WHERE id = ?`,
		b.FixRounds, b.ReviewNudges, b.Stalls, b.FooterWaits, b.ContinueNudges, b.SecureNudges, b.Compactions,
		b.Compacting, b.Effort, string(id))
}

// CountPermissionDenial adds one to the run's count of calls denied at once by its permission mode (SCENARIOS PM-15).
func (t *Tx) CountPermissionDenial(ctx context.Context, id model.RunID) error {
	return t.setRun(ctx, id, "permission denials",
		`UPDATE runs SET permission_denials = permission_denials + 1 WHERE id = ?`, string(id))
}

func (t *Tx) writeBudget(ctx context.Context, id model.RunID, b model.Budget) error {
	return t.setRun(ctx, id, "budget", `UPDATE runs SET fix_rounds = ?, review_nudges = ?, stalls = ?,
		input_tokens = ?, output_tokens = ?, total_tokens = ?, context_pct = ?, footer_waits = ?, continue_nudges = ?,
		secure_nudges = ?, seen_input = ?, seen_output = ?, billable_tokens = ?, compactions = ?, compacting = ?
		WHERE id = ?`, b.FixRounds, b.ReviewNudges, b.Stalls, b.InputTokens, b.OutputTokens, b.TotalTokens,
		b.ContextPct, b.FooterWaits, b.ContinueNudges, b.SecureNudges, b.SeenInput, b.SeenOutput, b.BillableTokens,
		b.Compactions, b.Compacting, string(id))
}
