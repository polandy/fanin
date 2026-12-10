package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// Layout of the compact verify views.
const (
	// VerifyStripLen is how many runs the history strip shows.
	VerifyStripLen = 6
	// verifyHeadLen is the length of a short head.
	verifyHeadLen = 7

	stripNone    = '.'
	stripPass    = 'p'
	stripFail    = 'f'
	stripOther   = '?'
	markRegress  = "REGRESSION"
	verdictNever = "never"
	noValue      = "-"
	indent       = "  "
)

// VerifyStatus renders the compact status of one project: a header, one line per feature (verdict, short head,
// age, history strip oldest first, regression marker) and the gap counts. history holds the features with a
// driven result; now dates the age.
func VerifyStatus(p wire.VerifyProject, history map[string]wire.VerifyHistory, now time.Time) string {
	if !p.Configured {
		return fmt.Sprintf("%s: %s\n", p.Project, p.Message)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (base %s @ %s)\n", p.Project, p.Base, shortHead(p.BaseSHA))
	width := 0
	for _, f := range p.Features {
		width = max(width, len(f.Name))
	}
	for _, f := range p.Features {
		verdict, head, age := verdictNever, noValue, noValue
		if f.Last != nil {
			verdict, head, age = f.Last.Verdict, shortHead(f.Last.Head), Age(now, f.Last.At)
		}
		h := history[f.Name]
		line := fmt.Sprintf("%-*s  %-7s %-*s %4s  %s", width, f.Name, verdict, verifyHeadLen, head, age, Strip(h))
		if h.Regression {
			line += "  " + markRegress
		}
		b.WriteString(line + "\n")
	}
	if p.Gaps != nil {
		fmt.Fprintf(&b, "gaps: %d never verified, %d unmapped files\n", len(p.Gaps.NeverVerified), p.Gaps.UnmappedTotal)
	}
	return b.String()
}

// Strip is the history strip: the newest VerifyStripLen driven runs, oldest first, p for a pass, f for a fail and
// ? for any other verdict, padded on the left with dots.
func Strip(h wire.VerifyHistory) string {
	runs := h.Runs
	if len(runs) > VerifyStripLen {
		runs = runs[:VerifyStripLen]
	}
	cells := make([]rune, VerifyStripLen)
	for i := range cells {
		cells[i] = stripNone
	}
	for i, r := range runs { // runs are newest first
		c := stripOther
		switch r.Verdict {
		case string(model.VerifyPass):
			c = stripPass
		case string(model.VerifyFail):
			c = stripFail
		}
		cells[VerifyStripLen-1-i] = c
	}
	return string(cells)
}

// VerifyShow renders one task's verify result: verdict, head, touched and driven features, reasons and evidence.
func VerifyShow(t wire.VerifyTask, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "task %s (%s)\n", t.TaskID, t.Project)
	switch {
	case !t.Configured:
		fmt.Fprintf(&b, "%s\n", t.Message)
		return b.String()
	case t.State == wire.VerifyStateNeverVerified:
		b.WriteString("never verified: no verify run is recorded for this task\n")
		return b.String()
	}
	fmt.Fprintf(&b, "verdict: %s (mode %s, run %s, PR #%d, head %s, %s ago, map from %s)\n",
		t.Verdict, t.Mode, t.Run, t.PR, shortHead(t.Head), Age(now, t.At), t.MapSource)
	fmt.Fprintf(&b, "touched: %s\n", joinOr(t.Touched))
	b.WriteString("driven:\n")
	if len(t.Driven) == 0 {
		b.WriteString(indent + noValue + "\n")
	}
	for _, d := range t.Driven {
		fmt.Fprintf(&b, "%s%s: %s\n", indent, d.Name, d.Verdict)
		for _, r := range d.Reasons {
			fmt.Fprintf(&b, "%s%s- %s\n", indent, indent, r)
		}
	}
	b.WriteString("reasons:\n")
	if len(t.Reasons) == 0 {
		b.WriteString(indent + noValue + "\n")
	}
	for _, r := range t.Reasons {
		fmt.Fprintf(&b, "%s- %s\n", indent, r)
	}
	b.WriteString("evidence:\n")
	switch {
	case t.Evidence.Error != "":
		fmt.Fprintf(&b, "%sunreadable: %s\n", indent, t.Evidence.Error)
	case t.Evidence.Swept:
		b.WriteString(indent + "swept: the evidence directory was removed\n")
	case len(t.Evidence.Files) == 0:
		b.WriteString(indent + noValue + "\n")
	}
	for _, f := range t.Evidence.Files {
		fmt.Fprintf(&b, "%s%-10s %s  %s\n", indent, f.Kind, f.Name, f.URL)
	}
	return b.String()
}

// Age is the compact age of at as of now: 45s, 12m, 3h, 2d; a future time is 0s.
func Age(now, at time.Time) string {
	d := max(now.Sub(at), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func shortHead(h string) string {
	if len(h) > verifyHeadLen {
		return h[:verifyHeadLen]
	}
	return h
}

func joinOr(s []string) string {
	if len(s) == 0 {
		return noValue
	}
	return strings.Join(s, ", ")
}
