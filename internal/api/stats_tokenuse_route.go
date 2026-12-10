package api

import (
	"context"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func init() { RegisterBuiltin(registerStatsTokenUse) }

// registerStatsTokenUse serves the token use per merged PR (SCENARIOS SF-44).
func registerStatsTokenUse(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/token-use", Handler: statsHandler(statsTokenUse)})
}

func statsTokenUse(ctx context.Context, q statsQuery) (any, error) {
	d, err := q.load(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	use := model.ComputeTokenUse(d.Tasks, q.window.Whole(), q.targets.SonnetMaxDiffLines)
	out := wire.StatsTokenUse{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
		All: tokenGroup(use.All), Projects: tokenGroups(use.Projects), Models: tokenGroups(use.Models),
		SonnetMaxDiffLines: use.MaxDiff, Candidates: []wire.StatsSonnetCandidate{}}
	for _, c := range use.Candidates {
		out.Candidates = append(out.Candidates, wire.StatsSonnetCandidate{TaskID: string(c.TaskID), Project: c.Project,
			Model: c.Model, DiffLines: c.DiffLines, Tokens: c.Tokens})
	}
	return out, nil
}

func tokenGroup(g model.TokenGroup) wire.StatsTokenGroup {
	return wire.StatsTokenGroup{Key: g.Key, Merged: g.Merged, WithTokens: g.WithTokens, Total: g.Total, P50: g.P50, P90: g.P90}
}

func tokenGroups(gs []model.TokenGroup) []wire.StatsTokenGroup {
	out := make([]wire.StatsTokenGroup, 0, len(gs))
	for _, g := range gs {
		out = append(out, tokenGroup(g))
	}
	return out
}
