package main

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
)

// percent scales a share to whole percent.
const percent = 100

// renderTaskTokens renders the project's per-task worker tokens with the quality record, or nothing when it has
// none (SCENARIOS OB-9, OB-10).
func renderTaskTokens(tasks []wire.TaskTokens, project string) string {
	var sb strings.Builder
	n := 0
	for _, t := range tasks {
		if t.Project != project {
			continue
		}
		if n == 0 {
			fmt.Fprintf(&sb, "%sworker tokens per task:\n", overviewIndent)
		}
		n++
		var sum wire.TokenTotal
		for _, m := range t.Models {
			sum.Input += m.Input
			sum.CacheCreation += m.CacheCreation
			sum.CacheRead += m.CacheRead
			sum.Output += m.Output
			sum.ModelCalls += m.ModelCalls
			sum.LateCalls += m.LateCalls
			sum.Subagent += m.Subagent
		}
		total := sum.Input + sum.CacheCreation + sum.CacheRead + sum.Output
		pr := "no PR"
		if t.PR > 0 {
			pr = fmt.Sprintf("#%d", t.PR)
		}
		usd := "unpriced (" + strings.Join(t.Unpriced, ", ") + ")"
		if t.USDEq != nil {
			usd = fmt.Sprintf("%.4f", *t.USDEq)
		}
		review := t.FirstReview
		if review == "" {
			review = overviewEmpty
		}
		fmt.Fprintf(&sb, "%s%s%s %s %s: %d tokens, USD-eq %s, cache read %d%%, late %d of %d calls, subagent %d%%, "+
			"first review %s, %d fix rounds, %d red CI\n", overviewIndent, overviewIndent, pr, t.TaskID, t.Title,
			total, usd, share(sum.CacheRead, sum.Input+sum.CacheCreation+sum.CacheRead), sum.LateCalls,
			sum.ModelCalls, share(sum.Subagent, total), review, t.FixRounds, t.RedCI)
	}
	return sb.String()
}

// share is part of whole in whole percent; 0 when whole is 0.
func share(part, whole int64) int64 {
	if whole == 0 {
		return 0
	}
	return part * percent / whole
}
