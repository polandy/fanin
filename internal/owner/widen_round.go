package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// ErrReviewUnreadable is a companion pass whose stored review result cannot be read; nothing is widened.
var ErrReviewUnreadable = errors.New("owner: the newest review result is unreadable")

// roundStart is the event that started the task's fix round, 0 for the round of its start: the newest red gate
// verdict or not-ready review that was the first on its head. A verdict without a head starts none (SCENARIOS SC-39).
func roundStart(ctx context.Context, tx *store.Tx, id model.TaskID) (int64, error) {
	gates, err := tx.TaskEventsOfType(ctx, id, model.EventGateVerdict)
	if err != nil {
		return 0, err
	}
	reviews, err := tx.TaskEventsOfType(ctx, id, model.EventReviewResult)
	if err != nil {
		return 0, err
	}
	evs := slices.Concat(gates, reviews)
	slices.SortFunc(evs, func(a, b model.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	var start int64
	seen := map[string]bool{}
	for _, ev := range evs {
		head := ev.Attrs[model.AttrHead]
		if !redVerdict(ev) || head == "" || seen[head] {
			continue
		}
		seen[head] = true
		start = ev.Seq
	}
	return start, nil
}

// redVerdict reports whether ev is a red gate verdict or a not-ready review.
func redVerdict(ev model.Event) bool {
	v := ev.Attrs[model.AttrVerdict]
	return ev.Type == model.EventGateVerdict && v == string(model.VerdictRed) ||
		ev.Type == model.EventReviewResult && v == string(model.ReviewNotReady)
}

// withBlockers is w.Companions with the texts of the blockers the newest review of w.PR left open, from the stored
// ledger; none when w has no companion facts (SCENARIOS SC-38).
func withBlockers(ctx context.Context, tx *store.Tx, task model.Task, w AutoWiden) (*scope.CompanionFacts, error) {
	if w.Companions == nil {
		return nil, nil
	}
	c := *w.Companions
	if w.PR == 0 {
		return &c, nil
	}
	reviews, err := tx.TaskEventsOfType(ctx, task.ID, model.EventReviewResult)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReviewUnreadable, err)
	}
	reviews = slices.DeleteFunc(reviews, func(ev model.Event) bool {
		return ev.Attrs[model.AttrVerdict] == string(model.ReviewFailed)
	})
	if len(reviews) == 0 || !redVerdict(reviews[len(reviews)-1]) {
		return &c, nil
	}
	head := reviews[len(reviews)-1].Attrs[model.AttrHead]
	ledger, _, err := tx.BlockerLedger(ctx, task.Project, w.PR)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReviewUnreadable, err)
	}
	for _, b := range ledger {
		if b.Open() && b.Class != model.BlockerFollowUp && head != "" && b.Head == head {
			c.Blockers = append(c.Blockers, b.Summary, b.Evidence, b.Acceptance)
		}
	}
	return &c, nil
}

// companionList names each companion with its rule.
func companionList(cs []scope.Companion) string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Path+" ("+c.Rule+")")
	}
	return strings.Join(out, ", ")
}
