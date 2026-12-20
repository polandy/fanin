package model

import (
	"math"
	"slices"
	"testing"
	"time"
)

func nearUSD(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func civil(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// TestPaidUSDSF56: see SCENARIOS SF-56. Each day costs its month's fee over that month's days, times the share of the
// day inside the window; a fee change applies from its day; no fee is nil, never 0.
func TestPaidUSDSF56(t *testing.T) {
	zurich := mustLoc(t, "Europe/Zurich")
	subs := []Subscription{{From: civil(2026, 1, 1), MonthlyUSD: 310}, {From: civil(2026, 3, 1), MonthlyUSD: 200}}
	at := func(m time.Month, d, h int) time.Time { return time.Date(2026, m, d, h, 0, 0, 0, zurich) }
	for _, tc := range []struct {
		name     string
		from, to time.Time
		want     float64
	}{
		{"whole_month", at(1, 1, 0), at(2, 1, 0), 310},
		{"across_month_boundary", at(1, 31, 0), at(2, 2, 0), 10 + 310.0/28},
		{"fee_change_mid_range", at(2, 28, 0), at(3, 2, 0), 310.0/28 + 200.0/31},
		{"half_a_day", at(1, 10, 0), at(1, 10, 12), 5},
		{"dst_day_counts_whole", at(3, 29, 0), at(3, 30, 0), 200.0 / 31},
	} {
		t.Run("SF-56_"+tc.name, func(t *testing.T) {
			got := PaidUSD(subs, tc.from, tc.to, zurich)
			if got == nil || !nearUSD(*got, tc.want) {
				t.Errorf("PaidUSD = %v; want %v", got, tc.want)
			}
		})
	}
	if got := PaidUSD(subs, at(12, 1, 0).AddDate(-1, 0, 0), at(12, 31, 0).AddDate(-1, 0, 0), zurich); got != nil {
		t.Errorf("SF-56: PaidUSD before the first fee = %v; want nil", *got)
	}
	if got := PaidUSD(nil, at(1, 1, 0), at(2, 1, 0), zurich); got != nil {
		t.Errorf("SF-56: PaidUSD without a subscription = %v; want nil", *got)
	}
}

func costRow(task, project, mdl string, at time.Time, in int64, usd *float64) TokenRow {
	c := TokenCount{Input: in, Output: in / 10}
	return TokenRow{TaskID: TaskID(task), Project: project, Model: mdl, At: at, Count: c, Billable: c.Billable(),
		RunID: "run-" + task, USD: usd}
}

func costInput(projects []string, subs []Subscription) CostInput {
	w := Window{From: ago(10 * Day), To: queryNow}
	d := Data{
		Tokens: []TokenRow{
			costRow("a1", projA, modelO, ago(Day), 1000, ptr(6)),
			costRow("a2", projA, modelS, ago(Day), 1000, ptr(2)),
			costRow("b1", projB, modelO, ago(2*Day), 1000, ptr(2)),
			costRow("b2", projB, modelO, ago(2*Day), 1000, ptr(2)),
			costRow("b3", projB, modelS, ago(2*Day), 500, nil),
		},
		Tasks: []TaskFacts{mergedAt("a1", projA, ago(Day)), mergedAt("b1", projB, ago(Day))},
	}
	cfg := CostConfig{Table: CostTable{Prices: []ListPrice{{Model: modelO, From: civil(2026, 1, 1), Input: 5, Output: 25}}},
		Subscription: subs}
	return CostInput{Span: Span{Window: w, Loc: time.UTC, Bucket: BucketDay}, All: d, Projects: projects, Config: cfg}
}

// TestComputeCostSF57: see SCENARIOS SF-57. API sums the priced rows, unpriced tokens count apart, the paid split
// by project, model and task adds up to paid, a project set gets its share, per-PR figures divide by the merges, and
// the top list breaks ties by task.
func TestComputeCostSF57(t *testing.T) {
	subs := []Subscription{{From: civil(2026, 1, 1), MonthlyUSD: 310}}
	c := ComputeCost(costInput(nil, subs))
	paid := PaidUSD(subs, ago(10*Day), queryNow, time.UTC)
	if c.PaidUSD == nil || !nearUSD(*c.PaidUSD, *paid) || !nearUSD(c.APIUSD, 12) {
		t.Fatalf("SF-57: paid %v api %v; want %v and 12", c.PaidUSD, c.APIUSD, *paid)
	}
	if c.UnpricedRows != 1 || c.UnpricedTokens != costRow("", "", "", queryNow, 500, nil).Billable || c.Rows != 5 {
		t.Errorf("SF-57: unpriced %d rows %d tokens of %d; want 1 row of the sonnet task", c.UnpricedRows,
			c.UnpricedTokens, c.Rows)
	}
	if c.Factor == nil || !nearUSD(*c.Factor, 12 / *paid) || c.Merged != 2 || !nearUSD(*c.APIPerMerge, 6) ||
		!nearUSD(*c.PaidPerMerge, *paid/2) {
		t.Errorf("SF-57: factor %v merged %d per merge %v %v", c.Factor, c.Merged, c.APIPerMerge, c.PaidPerMerge)
	}
	for name, groups := range map[string][]CostGroup{"project": c.ByProject, "model": c.ByModel} {
		var sum float64
		for _, g := range groups {
			sum += *g.PaidUSD
		}
		if !nearUSD(sum, *paid) {
			t.Errorf("SF-57: paid by %s adds up to %v; want %v", name, sum, *paid)
		}
	}
	var kinds float64
	for _, k := range c.ByKind {
		kinds += k.APIUSD
	}
	if !nearUSD(kinds, 12) || len(c.ByKind) != len(TokenKinds) {
		t.Errorf("SF-57: API by kind %+v adds up to %v; want 12", c.ByKind, kinds)
	}
	if len(c.Top) != 5 || c.Top[0].TaskID != "a1" || c.Top[1].TaskID != "a2" || c.Top[2].TaskID != "b1" ||
		c.Top[3].TaskID != "b2" || c.Top[0].Outcome != OutcomeMerged || c.Top[1].Outcome != "" || c.Top[1].Runs != 1 {
		t.Errorf("SF-57: top %+v; want a1, then a2, b1, b2 tied by task id", c.Top)
	}
	var series, seriesPaid float64
	for _, p := range c.Series {
		series += p.APIUSD
		if p.PaidUSD != nil {
			seriesPaid += *p.PaidUSD
		}
	}
	if !nearUSD(series, 12) || !nearUSD(seriesPaid, *paid) {
		t.Errorf("SF-57: series adds up to %v api, %v paid; want 12 and %v", series, seriesPaid, *paid)
	}
	set := ComputeCost(costInput([]string{projB}, subs))
	if set.PaidUSD == nil || !nearUSD(*set.PaidUSD, *paid*4/12) || !nearUSD(set.APIUSD, 4) {
		t.Errorf("SF-57: project set paid %v api %v; want a third of %v and 4", set.PaidUSD, set.APIUSD, *paid)
	}
	if !slices.Equal(set.EveryProject, c.EveryProject) || len(c.EveryProject) < 2 {
		t.Errorf("SF-57: every project of the set %+v; want all projects %+v", set.EveryProject, c.EveryProject)
	}
	var every int64
	for _, p := range c.EveryProject {
		every += p.Tokens
	}
	if every != c.Tokens {
		t.Errorf("SF-57: every project adds up to %d tokens; want %d", every, c.Tokens)
	}
}

// TestComputeCostNoFeeSF57: see SCENARIOS SF-57. Without a subscription paid, factor and every paid split are nil,
// never 0; without a merge the per-PR figures are nil.
func TestComputeCostNoFeeSF57(t *testing.T) {
	in := costInput(nil, nil)
	in.All.Tasks = nil
	c := ComputeCost(in)
	if c.PaidUSD != nil || c.Factor != nil || c.PaidPerMerge != nil || c.APIPerMerge != nil {
		t.Errorf("SF-57: paid %v factor %v per merge %v %v; want all nil", c.PaidUSD, c.Factor, c.PaidPerMerge,
			c.APIPerMerge)
	}
	for _, g := range append(c.ByProject, c.ByModel...) {
		if g.PaidUSD != nil {
			t.Errorf("SF-57: group %s paid %v; want nil", g.Key, *g.PaidUSD)
		}
	}
	for _, p := range c.Series {
		if p.PaidUSD != nil {
			t.Errorf("SF-57: bucket %v paid %v; want nil", p.Start, *p.PaidUSD)
		}
	}
}

// TestKindSplitSF57: see SCENARIOS SF-57. A row's USD splits over the kinds by the list price of its day and adds up
// to the row; without a price any more it splits by the billable weights.
func TestKindSplitSF57(t *testing.T) {
	tab := CostTable{Prices: []ListPrice{{Model: modelO, From: civil(2026, 1, 1), Input: 5, Output: 25}}}
	r := TokenRow{Model: modelO, At: queryNow, Count: TokenCount{Input: 100, Output: 100}, USD: ptr(3)}
	if got := kindSplit(tab, r); !nearUSD(got[0], 0.5) || !nearUSD(got[3], 2.5) {
		t.Errorf("SF-57: split %v; want input 0.5 and output 2.5", got)
	}
	r.Model = modelS
	if got := kindSplit(tab, r); !nearUSD(got[0], 0.5) || !nearUSD(got[3], 2.5) {
		t.Errorf("SF-57: weight split %v; want input 0.5 and output 2.5", got)
	}
	if got := kindSplit(tab, TokenRow{Count: TokenCount{Input: 1}}); got != [4]float64{} {
		t.Errorf("SF-57: unpriced split %v; want zeros", got)
	}
}

// TestRolledTokensSF54: see SCENARIOS SF-54. Rollup rows turn back into one priced and one unpriced row per bucket
// whose sums equal the rows they came from.
func TestRolledTokensSF54(t *testing.T) {
	rows := []TokenAt{
		{Project: projA, Model: modelO, At: ago(40 * Day), Count: TokenCount{Input: 10, CacheRead: 300}, USD: ptr(0.75)},
		{Project: projA, Model: modelO, At: ago(40 * Day), Count: TokenCount{Output: 7}},
	}
	got := RolledTokens(Rollup(RollupInput{Tokens: rows}, time.Time{}))
	if len(got) != 2 || got[0].USD == nil || !nearUSD(*got[0].USD, 0.75) || got[0].Count != rows[0].Count ||
		got[1].USD != nil || got[1].Count != rows[1].Count {
		t.Errorf("SF-54: rolled rows %+v; want the priced and the unpriced row back", got)
	}
	if out := RolledTokens([]RollupRow{{Metric: MetricTokensKind, Dimension: "nokind", Sum: 1}}); out != nil {
		t.Errorf("SF-54: a dimension without a kind gave %+v; want nothing", out)
	}
}
