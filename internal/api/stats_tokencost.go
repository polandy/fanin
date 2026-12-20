package api

import (
	"context"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// statsTokenCost answers GET /api/v1/stats/token-cost from the merged tasks' facts (SCENARIOS SF-48 to SF-50).
func statsTokenCost(ctx context.Context, q statsQuery) (any, error) {
	d, err := q.load(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	return q.tokenCostOf(d.Window(q.window.From, q.window.To)), nil
}

// tokenCostOf is the token cost answer over d, the rows of the query's window.
func (q statsQuery) tokenCostOf(d model.Data) wire.StatsTokenCost {
	c := model.SummarizeTokenCost(d.Tasks, q.targets.SonnetMaxDiffLines)
	out := wire.StatsTokenCost{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
		Projects: q.projectList(), TZ: q.tz(), DataFrom: q.dataFrom(d),
		Overall: tokenStatDTO(c.Overall), NoTokens: c.NoTokens, ByProject: tokenGroupsDTO(c.ByProject),
		ByModel: tokenGroupsDTO(c.ByModel), SonnetMaxDiffLines: q.targets.SonnetMaxDiffLines,
		Candidates: []wire.StatsSonnetCandidate{}}
	for _, k := range c.Candidates {
		out.Candidates = append(out.Candidates, wire.StatsSonnetCandidate{TaskID: string(k.TaskID), Project: k.Project,
			Model: k.Model, Tokens: k.Tokens, DiffLines: k.DiffLines})
	}
	return out
}

func tokenStatDTO(s model.TokenStat) wire.StatsTokenStat {
	return wire.StatsTokenStat{PRs: s.PRs, Total: s.Total, Median: s.Median, P90: s.P90}
}

func tokenGroupsDTO(gs []model.TokenGroup) []wire.StatsTokenGroup {
	out := make([]wire.StatsTokenGroup, 0, len(gs))
	for _, g := range gs {
		out = append(out, wire.StatsTokenGroup{Key: g.Key, PRs: g.PRs, Total: g.Total, Median: g.Median, P90: g.P90})
	}
	return out
}
