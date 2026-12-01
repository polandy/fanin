package api

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// snapshotTaskTokens caps the tasks the snapshot lists tokens for, newest first.
const snapshotTaskTokens = 50

// taskTokens reads the newest tasks' tokens and prices them (SCENARIOS OB-9, OB-10).
func taskTokens(ctx context.Context, src Source, prices map[string]model.Price) ([]wire.TaskTokens, error) {
	tasks, err := src.TaskTokens(ctx, snapshotTaskTokens)
	if err != nil {
		return nil, fmt.Errorf("read the per-task token ledger: %w", err)
	}
	out := make([]wire.TaskTokens, 0, len(tasks))
	for _, t := range tasks {
		dto := wire.TaskTokens{Project: t.Project, TaskID: string(t.TaskID), Title: t.Title, Shape: string(t.Shape),
			PR: t.PR, Models: []wire.TokenTotal{}, Unpriced: []string{},
			FirstReview: string(t.Quality.FirstReview), FixRounds: t.Quality.FixRounds, RedCI: t.Quality.RedCI}
		sum := 0.0
		for _, g := range t.ByModel {
			m := tokenDTO(g, prices)
			dto.Models = append(dto.Models, m)
			if m.USDEq == nil {
				dto.Unpriced = append(dto.Unpriced, g.Model)
				continue
			}
			sum += *m.USDEq
		}
		if len(dto.Unpriced) == 0 {
			dto.USDEq = &sum
		}
		slices.Sort(dto.Unpriced)
		out = append(out, dto)
	}
	return out, nil
}

// tokenDTO is the wire form of g; its USD-eq is null when its model has no price.
func tokenDTO(g model.TokenTotal, prices map[string]model.Price) wire.TokenTotal {
	dto := wire.TokenTotal{Project: g.Project, Shape: string(g.Shape), Model: g.Model, Phase: string(g.Phase),
		Calls: g.Calls, Missing: g.Missing, Input: g.Input, CacheCreation: g.CacheCreation, CacheRead: g.CacheRead,
		Output: g.Output, Billable: g.Billable(), ModelCalls: g.ModelCalls, LateCalls: g.LateCalls,
		Subagent: g.Subagent}
	if p, ok := prices[g.Model]; ok {
		usd := g.USD(p)
		dto.USDEq = &usd
	}
	return dto
}
