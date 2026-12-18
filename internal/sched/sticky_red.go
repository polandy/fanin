package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// StickyRedNote ends the reasons of a green read of a head whose CI was red before (SCENARIOS GH-83).
const StickyRedNote = "red earlier on this head; a later green attempt of the same head never counts, only a new head " +
	"can turn the gate green"

// stickyRed is res turned red again when an earlier verdict of task id was a CI red on res.Head: a green attempt of
// a check that was red on that head never makes the gate green (SCENARIOS GH-83).
func (s *Scheduler) stickyRed(ctx context.Context, id model.TaskID, res gate.Result) (gate.Result, error) {
	if !res.Verdict.IsGreen() || res.Head == "" || res.RerunGreen {
		return res, nil
	}
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return res, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	red, ok := earlierCIRed(evs, res.Head)
	if !ok {
		return res, nil
	}
	return gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Head: res.Head, Failed: slices.Clone(red.Red),
		RedKey: red.Cause, Reasons: []string{red.Summary, StickyRedNote}}, nil
}

// descriptionChecks are the checks that read only the PR title or body; a red of only these never pins a head,
// as a body edit re-runs them on the same head (SCENARIOS GH-93).
var descriptionChecks = []string{"description", "spec trailers", "conventional title", "title"}

// bodyOnlyRed reports whether every failed check in red reads only the PR description.
func bodyOnlyRed(red []string) bool {
	return len(red) > 0 && !slices.ContainsFunc(red, func(name string) bool {
		return !slices.Contains(descriptionChecks, strings.ToLower(strings.TrimSpace(name)))
	})
}

// earlierCIRed is the latest red CI verdict among evs on head that is not a description-only red.
func earlierCIRed(evs []model.Event, head string) (model.GateVerdict, bool) {
	for _, ev := range slices.Backward(evs) {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(ev)
		if err == nil && v.State == model.VerdictRed && v.Head == head && v.Reason == model.ReasonCIRed &&
			len(v.Red) > 0 && !bodyOnlyRed(v.Red) {
			return v, true
		}
	}
	return model.GateVerdict{}, false
}

// redReads counts the red CI verdicts among evs on head.
func redReads(evs []model.Event, head string) int {
	n := 0
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		if v, err := model.GateVerdictOf(ev); err == nil && v.State == model.VerdictRed && v.Head == head &&
			v.Reason == model.ReasonCIRed {
			n++
		}
	}
	return n
}
