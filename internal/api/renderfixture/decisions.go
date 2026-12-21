package renderfixture

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// ErrNoOverturn is the answer to an overturn: the fixture serves decisions read-only.
var ErrNoOverturn = errors.New("renderfixture: the fixture keeps its decisions as they are")

// decisionReader serves the fixture's decisions as the decisions log and the task read.
type decisionReader struct{ f *Fixture }

// newestFirst is the fixture's decisions, newest first; the cursor is the offset into this order.
func (r decisionReader) newestFirst() []model.Decision {
	ds := slices.Clone(r.f.Decisions)
	slices.SortStableFunc(ds, func(a, b model.Decision) int { return b.DecidedAt.Compare(a.DecidedAt) })
	return ds
}

func (r decisionReader) Decisions(_ context.Context, openOnly bool) ([]model.Decision, error) {
	var out []model.Decision
	for _, d := range r.newestFirst() {
		if !openOnly || d.State == model.DecisionPending || d.State == model.DecisionOpen {
			out = append(out, d)
		}
	}
	return out, nil
}

func (r decisionReader) DecisionsPage(_ context.Context, q store.DecisionQuery) (store.DecisionPage, error) {
	from := 0
	if q.Before != "" {
		n, err := strconv.Atoi(q.Before)
		if err != nil || n < 0 {
			return store.DecisionPage{}, fmt.Errorf("%w: before %q is no cursor; send the next_before of the previous page",
				store.ErrInvalid, q.Before)
		}
		from = n
	}
	text := strings.ToLower(q.Text)
	var match []model.Decision
	for _, d := range r.newestFirst() {
		chosen := ""
		if d.Chosen >= 0 && d.Chosen < len(d.Options) {
			chosen = d.Options[d.Chosen].Label
		}
		if (q.Project == "" || d.Project == q.Project) && (q.State == "" || string(d.State) == q.State) &&
			(text == "" || strings.Contains(strings.ToLower(d.Question+"\n"+chosen+"\n"+string(d.TaskID)), text)) {
			match = append(match, d)
		}
	}
	page := store.DecisionPage{Total: len(match)}
	if from < len(match) {
		end := min(from+q.Limit, len(match))
		page.Decisions = match[from:end]
		if end < len(match) {
			page.NextBefore = strconv.Itoa(end)
		}
	}
	return page, nil
}

func (r decisionReader) TaskDecisions(_ context.Context, task model.TaskID) ([]model.Decision, error) {
	var out []model.Decision
	for _, d := range r.f.Decisions {
		if d.TaskID == task {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b model.Decision) int { return a.DecidedAt.Compare(b.DecidedAt) })
	return out, nil
}

func (r decisionReader) OverturnDecision(context.Context, string, string) (owner.Overturn, error) {
	return owner.Overturn{}, ErrNoOverturn
}
