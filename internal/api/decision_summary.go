package api

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// decisionsSummary is the one-line summary of a task's decisions: "2 decided · in the spec · confirmed on merge
// #812". It names the spec state when the review blocks the PR for a decision the spec lacks, then each state with
// its count and PR. A task without decisions has none.
func decisionsSummary(ds []wire.Decision) string {
	if len(ds) == 0 {
		return ""
	}
	parts := []string{fmt.Sprintf("%d decided", len(ds))}
	live := 0
	missing := false
	counts := map[string]int{}
	pr := map[string]int{}
	for _, d := range ds {
		counts[d.State]++
		pr[d.State] = max(pr[d.State], d.PR)
		if d.State != string(model.DecisionVoid) && d.State != string(model.DecisionOverturned) {
			live++
		}
		missing = missing || d.SpecMissing
	}
	switch {
	case missing:
		parts = append(parts, "not in the spec yet")
	case live > 0:
		parts = append(parts, "in the spec")
	}
	one := len(counts) == 1
	for _, st := range []model.DecisionState{model.DecisionConfirmed, model.DecisionOpen, model.DecisionPending,
		model.DecisionOverturned, model.DecisionVoid} {
		n := counts[string(st)]
		if n == 0 {
			continue
		}
		parts = append(parts, stateSummary(st, n, pr[string(st)], one))
	}
	return strings.Join(parts, " · ")
}

// stateSummary words one state of the summary; a count shows only when more than one state is in it.
func stateSummary(st model.DecisionState, n, pr int, alone bool) string {
	word := map[model.DecisionState]string{model.DecisionConfirmed: "confirmed on merge", model.DecisionOpen: "pending",
		model.DecisionPending: "confirmed when it merges", model.DecisionOverturned: "overturned",
		model.DecisionVoid: "void"}[st]
	if pr > 0 {
		switch st {
		case model.DecisionConfirmed:
			word += fmt.Sprintf(" #%d", pr)
		case model.DecisionPending, model.DecisionOpen:
			word = fmt.Sprintf("confirmed when PR #%d merges", pr)
		}
	}
	if alone {
		return word
	}
	return fmt.Sprintf("%d %s", n, word)
}
