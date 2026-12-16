package model

import (
	"cmp"
	"slices"
	"strings"
)

// The token cost report (SCENARIOS SF-48 to SF-50).
const (
	// AttrDiffLines is the lines (added plus removed) a merged PR changed; absent when the diff was unreadable.
	AttrDiffLines = "diff_lines"
	// DiffLinesUnknown is TaskFacts.DiffLines of a merge that recorded no diff size.
	DiffLinesUnknown int64 = -1
	// TokenModelUnknown is the model of a ledger row that names none.
	TokenModelUnknown = "unknown"
	// OpusFamily is the model name part that makes a model an opus one.
	OpusFamily = "opus"
	// DefaultSonnetMaxDiffLines is the largest diff, in changed lines, of a merge flagged as likely solvable by sonnet.
	DefaultSonnetMaxDiffLines = 100
	tokenCostP90              = 0.90
	tokenCostMedian           = 0.50
)

// FixRoundKinds are the nudge kinds that count as a fix round.
var FixRoundKinds = []NudgeKind{NudgeKindFix, NudgeKindReview, NudgeKindConflict}

// TokenStat is the billable tokens of the merged PRs of one group.
type TokenStat struct {
	// PRs is the merged tasks with token data in the group.
	PRs    int
	Total  int64
	Median float64
	P90    float64
}

// TokenGroup is the TokenStat of one project or model.
type TokenGroup struct {
	Key string
	TokenStat
}

// SonnetCandidate is a merged task that ran mostly on opus, needed no fix round and changed a small diff.
type SonnetCandidate struct {
	TaskID    TaskID
	Project   string
	Model     string
	Tokens    int64
	DiffLines int64
}

// TokenCost is the token use per merged PR over a window.
type TokenCost struct {
	Overall TokenStat
	// NoTokens counts the merged tasks without any ledger row; they are in no stat.
	NoTokens   int
	ByProject  []TokenGroup
	ByModel    []TokenGroup
	Candidates []SonnetCandidate
}

// SummarizeTokenCost sums the tokens of each merged task over all its runs, per project and per model (a task on
// several models counts once in each), and flags the opus tasks with no fix round and at most maxDiffLines changed
// lines; a task whose diff is unknown is never flagged.
func SummarizeTokenCost(tasks []TaskFacts, maxDiffLines int64) TokenCost {
	var out TokenCost
	var all []float64
	byProject, byModel := map[string][]float64{}, map[string][]float64{}
	for _, t := range tasks {
		if t.Outcome != OutcomeMerged {
			continue
		}
		if len(t.ModelTokens) == 0 {
			out.NoTokens++
			continue
		}
		all = append(all, float64(t.BillableTokens))
		byProject[t.Project] = append(byProject[t.Project], float64(t.BillableTokens))
		top := ""
		for m, n := range t.ModelTokens {
			byModel[m] = append(byModel[m], float64(n))
			if top == "" || n > t.ModelTokens[top] || n == t.ModelTokens[top] && m < top {
				top = m
			}
		}
		if strings.Contains(strings.ToLower(top), OpusFamily) && t.FixRounds == 0 && t.DiffLines != DiffLinesUnknown &&
			t.DiffLines <= maxDiffLines {
			out.Candidates = append(out.Candidates, SonnetCandidate{TaskID: t.TaskID, Project: t.Project, Model: top,
				Tokens: t.BillableTokens, DiffLines: t.DiffLines})
		}
	}
	out.Overall = tokenStat(all)
	out.ByProject, out.ByModel = tokenGroups(byProject), tokenGroups(byModel)
	slices.SortFunc(out.Candidates, func(a, b SonnetCandidate) int {
		return cmp.Or(cmp.Compare(b.Tokens, a.Tokens), cmp.Compare(a.TaskID, b.TaskID))
	})
	return out
}

func tokenStat(vals []float64) TokenStat {
	s := TokenStat{PRs: len(vals)}
	for _, v := range vals {
		s.Total += int64(v)
	}
	if m := percentile(vals, tokenCostMedian); m != nil {
		s.Median = *m
	}
	if p := percentile(vals, tokenCostP90); p != nil {
		s.P90 = *p
	}
	return s
}

func tokenGroups(by map[string][]float64) []TokenGroup {
	var out []TokenGroup
	for k, v := range by {
		out = append(out, TokenGroup{Key: k, TokenStat: tokenStat(v)})
	}
	slices.SortFunc(out, func(a, b TokenGroup) int { return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.Key, b.Key)) })
	return out
}
