package main

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// Layout of the gate phase lines (SCENARIOS ST-8 to ST-10).
const (
	gateTitle    = "Gate"
	gateNeedsYou = "needs you"
	gateGating   = string(model.TaskGating)
	// gateLabelWidth aligns the values of the condition rows of fanin why.
	gateLabelWidth = 13
	envColumns     = "COLUMNS"
	// gateHeadLen is how much of a head is shown, as the gate sentences show it.
	gateHeadLen = 7
)

// cliGateClock dates the age of a gate phase; tests replace it.
var cliGateClock clock.Clock = clock.Real{}

// gatePhaseOrder is the order of the gating group; a phase it lacks sorts last.
var gatePhaseOrder = []model.GatePhase{model.GatePhaseMerging, model.GatePhaseTurn, model.GatePhaseCI,
	model.GatePhaseReview, model.GatePhaseCatchUp, model.GatePhaseFixing, model.GatePhaseHeld, model.GatePhaseUnreadable}

// gateActors names who acts for each waits_on; another value is printed as sent.
var gateActors = map[string]string{
	gate.WaitsOnOwner: "you", gate.WaitsOnWorker: "the worker", gate.WaitsOnFanin: "fanind",
	gate.WaitsOnForge: "the forge", gate.WaitsOnCI: "CI", gate.WaitsOnReview: "the reviewer",
	gate.WaitsOnHold: "the hold", gate.WaitsOnTurn: "the merge line",
}

// columns is $COLUMNS; 0 means no limit.
func columns(getenv func(string) string) int {
	n, err := strconv.Atoi(getenv(envColumns))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// renderGate lists the gating tasks of projects, those that wait on the owner first; empty without any.
func renderGate(tasks []wire.Task, projects []string, now time.Time, width int) string {
	var owner, rest []wire.Task
	for _, t := range tasks {
		switch {
		case t.Gate == nil || !slices.Contains(projects, t.Project):
		case t.Gate.WaitsOn == gate.WaitsOnOwner:
			owner = append(owner, t)
		default:
			rest = append(rest, t)
		}
	}
	older := func(a, b wire.Task) int {
		unknown := cmp.Compare(boolRank(a.Gate.Since.IsZero()), boolRank(b.Gate.Since.IsZero()))
		return cmp.Or(unknown, a.Gate.Since.Compare(b.Gate.Since), cmp.Compare(a.ID, b.ID))
	}
	slices.SortFunc(owner, older)
	slices.SortFunc(rest, func(a, b wire.Task) int {
		return cmp.Or(cmp.Compare(gateRank(a.Gate.Phase), gateRank(b.Gate.Phase)), older(a, b))
	})
	var sb strings.Builder
	for _, g := range []struct {
		title string
		tasks []wire.Task
	}{{gateNeedsYou, owner}, {gateGating, rest}} {
		if len(g.tasks) == 0 {
			continue
		}
		sb.WriteString(overviewIndent + g.title + "\n")
		for _, t := range g.tasks {
			sb.WriteString(gateLine(t, now, width) + "\n")
		}
	}
	return sb.String()
}

func gateRank(phase string) int {
	if i := slices.Index(gatePhaseOrder, model.GatePhase(phase)); i >= 0 {
		return i
	}
	return len(gatePhaseOrder)
}

// gateLine is one task's line; a line wider than width loses its detail.
func gateLine(t wire.Task, now time.Time, width int) string {
	fields := []string{t.ID, t.Gate.Word, gateAge(now, t.Gate.Since)}
	if t.PR > 0 {
		fields = append(fields, fmt.Sprintf("#%d", t.PR))
	}
	line := overviewIndent + overviewIndent + strings.Join(fields, fieldSpacer)
	detail := gateDetail(*t.Gate, now)
	if detail == "" {
		return line
	}
	full := line + fieldSpacer + detail
	if width > 0 && utf8.RuneCountInString(full) > width {
		return line
	}
	return full
}

func gateDetail(g wire.Gate, now time.Time) string {
	switch model.GatePhase(g.Phase) {
	case model.GatePhaseCI:
		detail := fmt.Sprintf("%d/%d", g.CI.Green, g.CI.Total)
		if g.ETA != nil && g.ETA.After(now) {
			detail += fmt.Sprintf(", about %d min", int(math.Ceil(g.ETA.Sub(now).Minutes())))
		}
		if model.GateReview(g.Review.State) == model.GateReviewReady {
			detail += "; review ready"
		}
		return detail
	case model.GatePhaseReview:
		if g.CI.Total > 0 {
			return fmt.Sprintf("CI %d/%d", g.CI.Green, g.CI.Total)
		}
		return ""
	case model.GatePhaseTurn:
		if g.Turn.Ahead != "" {
			return "behind " + g.Turn.Ahead
		}
	}
	return g.Sentence
}

// gateAge is how long ago since was, in words; "-" when nothing says.
func gateAge(now, since time.Time) string {
	if since.IsZero() {
		return statusNone
	}
	d := max(now.Sub(since), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
}

// renderWhyGate is the answer of fanin why for a gating task.
func renderWhyGate(id string, w wire.Why, now time.Time, width int) string {
	g := *w.Gate
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s%s%s %s", id, fieldSpacer, g.Word, gateAge(now, g.Since))
	if g.Head != "" {
		sb.WriteString(fieldSpacer + "head " + g.Head[:min(len(g.Head), gateHeadLen)])
	}
	fmt.Fprintf(&sb, "\n\n%s\n\n", w.Sentence)
	row := func(label, state, rest string) {
		line := fmt.Sprintf("%s%-*s%s", overviewIndent, gateLabelWidth, label, state)
		keep := utf8.RuneCountInString(line)
		line += rest
		if r := []rune(line); width > 0 && len(r) > width {
			line = strings.TrimRight(string(r[:max(width, keep)]), " ")
		}
		sb.WriteString(line + "\n")
	}
	base, behind := g.Base.State, ""
	switch model.GateBase(g.Base.State) {
	case model.GateBaseUpToDate:
		base = "yes"
	case model.GateBaseBehind:
		behind = fmt.Sprintf(" %d", g.Base.Behind)
	}
	row("up to date", base, behind)
	ci := fmt.Sprintf("%s%d/%d", fieldSpacer, g.CI.Green, g.CI.Total)
	if len(g.CI.Open) > 0 {
		ci += " · open: " + strings.Join(g.CI.Open, ", ")
	}
	if len(g.CI.Failed) > 0 {
		ci += " · failed: " + strings.Join(g.CI.Failed, ", ")
	}
	row("CI", g.CI.State, ci)
	row("review", g.Review.State, "")
	ahead := ""
	if g.Turn.Ahead != "" {
		ahead = fieldSpacer + "behind " + g.Turn.Ahead
	}
	row("merge turn", g.Turn.State, ahead)
	fmt.Fprintf(&sb, "\nwho acts: %s\n", cmp.Or(gateActors[g.WaitsOn], g.WaitsOn))
	if next := nextLook(g, w.NextLook, now); next != "" {
		fmt.Fprintf(&sb, "next look: %s\n", next)
	}
	return sb.String()
}

// nextLook says when fanind looks at the gate again at the latest; empty when no timer says.
func nextLook(g wire.Gate, due *time.Time, now time.Time) string {
	if g.WaitsOn == gate.WaitsOnOwner {
		return "after your action"
	}
	if due == nil {
		return ""
	}
	left := due.Sub(now)
	if left <= 0 {
		return "due now"
	}
	unit := time.Second
	if left >= time.Minute {
		unit = time.Minute
	}
	// Rounded up, so the line stays an upper bound.
	left = (left + unit - 1).Truncate(unit)
	latest := "at the latest in " + gateAge(now, now.Add(-left))
	if model.GatePhase(g.Phase) == model.GatePhaseCI {
		return "when a check finishes, " + latest
	}
	return latest
}
