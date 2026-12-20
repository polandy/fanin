package api

import (
	"context"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// statsCost answers GET /api/v1/stats/cost (SCENARIOS SF-56 to SF-58).
func statsCost(ctx context.Context, q statsQuery) (any, error) {
	d, err := q.reader.StatsData(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	return q.costOf(d.Window(q.window.From, q.window.To)), nil
}

// costOf is the cost answer over all, every project's rows of the query's window.
func (q statsQuery) costOf(all model.Data) wire.StatsCost {
	var cfg model.CostConfig
	if q.cost != nil {
		cfg = q.cost()
	}
	c := model.ComputeCost(model.CostInput{Span: q.span, All: all, Projects: q.projects, Config: cfg})
	out := wire.StatsCost{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
		Projects: q.projectList(), TZ: q.tz(), Bucket: string(q.span.Bucket), DataFrom: q.dataFrom(all),
		PaidUSD: c.PaidUSD, APIUSD: c.APIUSD, Factor: c.Factor, Tokens: c.Tokens, UnpricedTokens: c.UnpricedTokens,
		Rows: c.Rows, UnpricedRows: c.UnpricedRows, Merged: c.Merged, PaidPerMerge: c.PaidPerMerge,
		APIPerMerge: c.APIPerMerge, ByProject: costGroupsDTO(c.ByProject), ByModel: costGroupsDTO(c.ByModel),
		ByKind: kindCostsDTO(c.ByKind), Top: []wire.StatsCostTask{}, Series: []wire.StatsCostPoint{},
		Prices: []wire.StatsPrice{}, Subscription: []wire.StatsSubscription{}, EveryProject: []wire.StatsProjectTokens{}}
	for _, p := range c.EveryProject {
		out.EveryProject = append(out.EveryProject, wire.StatsProjectTokens{Project: p.Project, Tokens: p.Tokens})
	}
	for _, t := range c.Top {
		out.Top = append(out.Top, wire.StatsCostTask{TaskID: string(t.TaskID), Project: t.Project,
			URL: notify.TaskPath + string(t.TaskID), APIUSD: t.APIUSD, PaidUSD: t.PaidUSD, Tokens: t.Tokens,
			Runs: t.Runs, Outcome: string(t.Outcome)})
	}
	for _, p := range c.Series {
		pt := wire.StatsCostPoint{Start: p.Start, APIUSD: p.APIUSD, PaidUSD: p.PaidUSD, ByModel: []wire.StatsModelUSD{}}
		for _, m := range p.ByModel {
			pt.ByModel = append(pt.ByModel, wire.StatsModelUSD{Model: m.Model, APIUSD: m.APIUSD})
		}
		out.Series = append(out.Series, pt)
	}
	for _, p := range cfg.Table.Prices {
		wp := wire.StatsPrice{Model: p.Model, From: p.From.Format(model.PriceDateLayout), Input: p.Input,
			CacheWrite: p.CacheWrite, CacheRead: p.CacheRead, Output: p.Output}
		if !p.Checked.IsZero() {
			wp.Checked = p.Checked.Format(model.PriceDateLayout)
		}
		out.Prices = append(out.Prices, wp)
	}
	for _, s := range cfg.Subscription {
		out.Subscription = append(out.Subscription, wire.StatsSubscription{From: s.From.Format(model.PriceDateLayout),
			MonthlyUSD: s.MonthlyUSD})
	}
	if q.usage != nil {
		for _, u := range q.usage() {
			wu := wire.StatsUsage{Kind: u.Kind, At: u.At, Unknown: u.Unknown, Windows: []wire.StatsUsageWindow{}}
			for _, w := range u.Windows {
				wu.Windows = append(wu.Windows, wire.StatsUsageWindow{Name: w.Name, UsedPct: w.UsedPct,
					ResetsAt: w.ResetsAt, Model: w.Model})
			}
			out.Limits = append(out.Limits, wu)
		}
	}
	return out
}

func costGroupsDTO(gs []model.CostGroup) []wire.StatsCostGroup {
	out := make([]wire.StatsCostGroup, 0, len(gs))
	for _, g := range gs {
		out = append(out, wire.StatsCostGroup{Key: g.Key, APIUSD: g.APIUSD, PaidUSD: g.PaidUSD, Tokens: g.Tokens,
			UnpricedTokens: g.UnpricedTokens, Kinds: kindCostsDTO(g.Kinds), Merged: g.Merged})
	}
	return out
}

func kindCostsDTO(ks []model.KindCost) []wire.StatsKindCost {
	out := make([]wire.StatsKindCost, 0, len(ks))
	for _, k := range ks {
		out = append(out, wire.StatsKindCost{Kind: string(k.Kind), Tokens: k.Tokens, APIUSD: k.APIUSD})
	}
	return out
}
