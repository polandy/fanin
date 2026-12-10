package model

import (
	"cmp"
	"slices"
	"strings"
)

// ModelUnknown is the model group of merged tasks without token data.
const ModelUnknown = "unknown"

// DefaultSonnetMaxDiffLines is the largest merged diff, in changed lines, that still flags an opus task as likely
// solvable by sonnet; stats.sonnet_candidate_max_diff_lines overrides it.
const DefaultSonnetMaxDiffLines = 150

// opusFamily is the part of a model name that marks an opus model.
const opusFamily = "opus"

// TokenGroup is the token use of the merged tasks of one project or model; the key is empty for all of them.
type TokenGroup struct {
	Key string
	// Merged counts the merged tasks, WithTokens those with token data; the figures use only those.
	Merged, WithTokens int
	// Total is the billable tokens of all runs of the tasks; P50 and P90 are per task, nearest-rank.
	Total    int64
	P50, P90 *float64
}

// SonnetCandidate is a merged opus task with no fix round and a small diff.
type SonnetCandidate struct {
	TaskID    TaskID
	Project   string
	Model     string
	DiffLines int
	Tokens    int64
}

// TokenUse is the token use of the merged tasks in a scope.
type TokenUse struct {
	All      TokenGroup
	Projects []TokenGroup
	// Models groups the tasks by their main model (TaskFacts.Model).
	Models []TokenGroup
	// Candidates are the tasks likely solvable by sonnet, the costliest first.
	Candidates []SonnetCandidate
	// MaxDiff is the diff size threshold the candidates were judged by.
	MaxDiff int
}

// SonnetCandidateOf reports whether f ran on opus with no fix round and a known diff of at most maxDiff lines.
func SonnetCandidateOf(f TaskFacts, maxDiff int) bool {
	return f.Outcome == OutcomeMerged && strings.Contains(strings.ToLower(f.Model), opusFamily) && f.FixRounds == 0 &&
		f.DiffLines != DiffUnknown && f.DiffLines <= maxDiff
}

// ComputeTokenUse sums the billable tokens per merged task (all runs, retries included) over the tasks finished
// in sc, overall, per project and per main model, with the median and p90 per task (SCENARIOS SF-44). A merged
// task without token data counts as merged but gives no sample.
func ComputeTokenUse(tasks []TaskFacts, sc Scope, maxDiff int) TokenUse {
	var all []TaskFacts
	byProject, byModel := map[string][]TaskFacts{}, map[string][]TaskFacts{}
	out := TokenUse{MaxDiff: maxDiff}
	for _, f := range tasks {
		if f.Outcome != OutcomeMerged || f.FinishedAt.IsZero() || !sc.has(f.FinishedAt) {
			continue
		}
		all = append(all, f)
		byProject[f.Project] = append(byProject[f.Project], f)
		key := f.Model
		if key == "" {
			key = ModelUnknown
		}
		byModel[key] = append(byModel[key], f)
		if SonnetCandidateOf(f, maxDiff) {
			out.Candidates = append(out.Candidates, SonnetCandidate{TaskID: f.TaskID, Project: f.Project, Model: f.Model,
				DiffLines: f.DiffLines, Tokens: f.BillableTokens})
		}
	}
	out.All = tokenGroup("", all)
	out.Projects, out.Models = tokenGroups(byProject), tokenGroups(byModel)
	slices.SortFunc(out.Candidates, func(a, b SonnetCandidate) int {
		if a.Tokens != b.Tokens {
			return cmp.Compare(b.Tokens, a.Tokens)
		}
		return strings.Compare(string(a.TaskID), string(b.TaskID))
	})
	return out
}

func tokenGroups(m map[string][]TaskFacts) []TokenGroup {
	var out []TokenGroup
	for k, fs := range m {
		out = append(out, tokenGroup(k, fs))
	}
	slices.SortFunc(out, func(a, b TokenGroup) int { return strings.Compare(a.Key, b.Key) })
	return out
}

func tokenGroup(key string, fs []TaskFacts) TokenGroup {
	g := TokenGroup{Key: key, Merged: len(fs)}
	var samples []float64
	for _, f := range fs {
		if f.BillableTokens == 0 {
			continue
		}
		g.WithTokens++
		g.Total += f.BillableTokens
		samples = append(samples, float64(f.BillableTokens))
	}
	g.P50, g.P90 = percentile(samples, 0.50), percentile(samples, 0.90)
	return g
}
