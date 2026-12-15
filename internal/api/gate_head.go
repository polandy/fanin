package api

import (
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// gateStartedHeadSep joins the PR reference and the head in a gate_started detail ("#<pr> at <sha>").
const gateStartedHeadSep = " at "

// gateStartedHead is the head a gate_started event names; empty when its detail names none.
func gateStartedHead(ev model.Event) string {
	_, head, ok := strings.Cut(ev.Detail, gateStartedHeadSep)
	if !ok {
		return ""
	}
	return strings.TrimSpace(head)
}

// verdictStale reports whether the gate has started on a head other than the verdict's, after the verdict. A
// verdict with an empty head is stale once a gate start is known: its head cannot be shown to be the current one.
// Without a gate start nothing newer is known and the verdict stands (SCENARIOS UI-31).
func verdictStale(verdict model.Event, v model.GateVerdict, started model.Event, ok bool) bool {
	if !ok || started.Seq < verdict.Seq {
		return false
	}
	head := gateStartedHead(started)
	return head != "" && head != v.Head
}
