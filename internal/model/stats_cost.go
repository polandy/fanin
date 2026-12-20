package model

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// CostTopTasks is how many tasks the cost answer lists, by API equivalent (SCENARIOS SF-57).
const CostTopTasks = 10

// Subscription is the monthly fee in USD in force from a calendar day on, until the next one's day.
type Subscription struct {
	From       time.Time
	MonthlyUSD float64
}

// CostConfig is what the cost answer prices with: the dated list prices and the dated subscription fee.
type CostConfig struct {
	Table        CostTable
	Subscription []Subscription
}

// feeOn is the monthly fee in force on the calendar day of day in its zone; false before the first subscription.
func feeOn(subs []Subscription, day time.Time) (float64, bool) {
	y, m, d := day.Date()
	civil := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	var best *Subscription
	for i := range subs {
		s := &subs[i]
		if !s.From.After(civil) && (best == nil || s.From.After(best.From)) {
			best = s
		}
	}
	if best == nil {
		return 0, false
	}
	return best.MonthlyUSD, true
}

// PaidUSD is the subscription fee prorated to (from, to] (SCENARIOS SF-56): each calendar day of loc costs the fee of
// its month over that month's days, times the share of the day inside the window. Nil when no day of the window has
// a fee, never 0.
func PaidUSD(subs []Subscription, from, to time.Time, loc *time.Location) *float64 {
	var sum float64
	covered := false
	y, m, d := from.In(loc).Date()
	for day := time.Date(y, m, d, 0, 0, 0, 0, loc); day.Before(to); {
		next := time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, loc)
		lo, hi := maxTime(day, from), minTime(next, to)
		if fee, ok := feeOn(subs, day); ok && hi.After(lo) {
			days := time.Date(day.Year(), day.Month()+1, 0, 0, 0, 0, 0, loc).Day()
			sum += fee / float64(days) * hi.Sub(lo).Seconds() / next.Sub(day).Seconds()
			covered = true
		}
		day = next
	}
	if !covered {
		return nil
	}
	return &sum
}

// KindCost is the tokens of one kind and their API equivalent.
type KindCost struct {
	Kind   TokenKind
	Tokens int64
	APIUSD float64
}

// CostGroup is the cost of one project or model: API equivalent, its share of the paid fee and the tokens by kind.
type CostGroup struct {
	Key    string
	APIUSD float64
	// PaidUSD is the group's share of the fee by API equivalent; nil without a fee.
	PaidUSD *float64
	// Tokens is the billable tokens; UnpricedTokens those of them without a price.
	Tokens, UnpricedTokens int64
	Kinds                  []KindCost
	// Merged is the merged tasks of a project; models have none.
	Merged int
}

// CostTask is one task's cost in the window, merged or not.
type CostTask struct {
	TaskID  TaskID
	Project string
	APIUSD  float64
	PaidUSD *float64
	Tokens  int64
	Runs    int
	// Outcome is the task's outcome when it finished in the window, else empty.
	Outcome Outcome
}

// BucketSpend is the API equivalent of one model in a series bucket.
type BucketSpend struct {
	Model  string
	APIUSD float64
}

// CostPoint is one series bucket: the API equivalent by model and the prorated fee.
type CostPoint struct {
	Start   time.Time
	APIUSD  float64
	ByModel []BucketSpend
	PaidUSD *float64
}

// Cost is the cost answer over a window (SCENARIOS SF-56, SF-57).
type Cost struct {
	// PaidUSD is the prorated fee, for a project set its share by API equivalent; nil without a fee.
	PaidUSD *float64
	APIUSD  float64
	// Factor is APIUSD over PaidUSD; nil without a fee or when nothing was paid.
	Factor *float64
	// Tokens is the billable tokens of every row; UnpricedTokens and UnpricedRows are the rows without a price,
	// left out of APIUSD.
	Tokens, UnpricedTokens int64
	Rows, UnpricedRows     int
	Merged                 int
	// PaidPerMerge and APIPerMerge are nil without a merge (and PaidPerMerge without a fee).
	PaidPerMerge, APIPerMerge *float64
	ByProject, ByModel        []CostGroup
	ByKind                    []KindCost
	Top                       []CostTask
	Series                    []CostPoint
	// EveryProject is the billable tokens of each project with rows in the window, whatever the set.
	EveryProject []ProjectTokens
}

// ProjectTokens is the billable tokens of one project.
type ProjectTokens struct {
	Project string
	Tokens  int64
}

// CostInput is what Cost reads: the span, every project's rows of the window, the project set and the prices.
type CostInput struct {
	Span     Span
	All      Data
	Projects []string
	Config   CostConfig
}

// ComputeCost is the paid fee against the API list-price equivalent of the tokens (SCENARIOS SF-56, SF-57). The fee of a
// project set is the set's share of the API equivalent of all projects; groups and tasks split the paid figure by
// their share of the API equivalent, so their parts add up to it.
func ComputeCost(in CostInput) Cost {
	w := in.Span.Window
	set := in.All.ForProjects(in.Projects)
	acc := newCostAcc(in.Config.Table)
	for _, r := range set.Tokens {
		if w.Contains(r.At) {
			acc.addRow(r)
		}
	}
	for _, f := range set.Tasks {
		if w.Contains(f.FinishedAt) {
			acc.addFacts(f)
		}
	}
	out := acc.out
	paid, share := paidShare(in, out.APIUSD)
	out.PaidUSD = paid
	part := func(api float64) *float64 {
		if paid == nil || out.APIUSD <= 0 {
			return nil
		}
		return ptr(*paid * api / out.APIUSD)
	}
	if paid != nil && *paid > 0 {
		out.Factor = ptr(out.APIUSD / *paid)
	}
	if out.Merged > 0 {
		out.APIPerMerge = ptr(out.APIUSD / float64(out.Merged))
		if paid != nil {
			out.PaidPerMerge = ptr(*paid / float64(out.Merged))
		}
	}
	out.ByProject, out.ByModel = costGroups(acc.byProject, part), costGroups(acc.byModel, part)
	for _, k := range TokenKinds {
		if kc := acc.kinds[k]; kc != nil {
			out.ByKind = append(out.ByKind, *kc)
		}
	}
	out.Top = acc.top(part)
	out.Series = costSeries(in.Span, set.Tokens, in.Config.Subscription, share)
	out.EveryProject = everyProject(w, in.All.Tokens)
	return out
}

// everyProject is the billable tokens per project of the window's rows, by name.
func everyProject(w Window, rows []TokenRow) []ProjectTokens {
	by := map[string]int64{}
	for _, r := range rows {
		if w.Contains(r.At) {
			by[r.Project] += r.Billable
		}
	}
	out := make([]ProjectTokens, 0, len(by))
	for p, n := range by {
		out = append(out, ProjectTokens{Project: p, Tokens: n})
	}
	slices.SortFunc(out, func(x, y ProjectTokens) int { return cmp.Compare(x.Project, y.Project) })
	return out
}

// paidShare is the prorated fee of the input's window and the share of it the project set takes: its API
// equivalent over that of all projects. The fee is nil without a subscription, and for a set when nothing was spent.
func paidShare(in CostInput, setAPI float64) (*float64, float64) {
	w := in.Span.Window
	paid := PaidUSD(in.Config.Subscription, w.From, w.To, in.Span.loc())
	if len(in.Projects) == 0 || paid == nil {
		return paid, 1
	}
	var allAPI float64
	for _, r := range in.All.Tokens {
		if w.Contains(r.At) && r.USD != nil {
			allAPI += *r.USD
		}
	}
	if allAPI <= 0 {
		return nil, 0
	}
	share := setAPI / allAPI
	return ptr(*paid * share), share
}

// costAcc sums the ledger rows and facts of a window into the cost answer.
type costAcc struct {
	table              CostTable
	out                Cost
	byProject, byModel map[string]*CostGroup
	kinds              map[TokenKind]*KindCost
	tasks              map[TaskID]*CostTask
	runs               map[TaskID]map[string]bool
}

func newCostAcc(t CostTable) *costAcc {
	return &costAcc{table: t, byProject: map[string]*CostGroup{}, byModel: map[string]*CostGroup{},
		kinds: map[TokenKind]*KindCost{}, tasks: map[TaskID]*CostTask{}, runs: map[TaskID]map[string]bool{}}
}

func group(by map[string]*CostGroup, k string) *CostGroup {
	g := by[k]
	if g == nil {
		g = &CostGroup{Key: k}
		by[k] = g
	}
	return g
}

func (a *costAcc) addRow(r TokenRow) {
	a.out.Rows++
	a.out.Tokens += r.Billable
	p, m := group(a.byProject, r.Project), group(a.byModel, r.Model)
	p.Tokens += r.Billable
	m.Tokens += r.Billable
	split := kindSplit(a.table, r)
	for i, k := range TokenKinds {
		kc := a.kinds[k]
		if kc == nil {
			kc = &KindCost{Kind: k}
			a.kinds[k] = kc
		}
		kc.Tokens += k.Of(r.Count)
		kc.APIUSD += split[i]
		addKind(m, k, k.Of(r.Count), split[i])
		addKind(p, k, k.Of(r.Count), split[i])
	}
	var usd float64
	if r.USD == nil {
		a.out.UnpricedRows++
		a.out.UnpricedTokens += r.Billable
		p.UnpricedTokens += r.Billable
		m.UnpricedTokens += r.Billable
	} else {
		usd = *r.USD
		a.out.APIUSD += usd
		p.APIUSD += usd
		m.APIUSD += usd
	}
	if r.TaskID == "" {
		return
	}
	t := a.tasks[r.TaskID]
	if t == nil {
		t = &CostTask{TaskID: r.TaskID, Project: r.Project}
		a.tasks[r.TaskID] = t
		a.runs[r.TaskID] = map[string]bool{}
	}
	t.Tokens += r.Billable
	t.APIUSD += usd
	if r.RunID != "" {
		a.runs[r.TaskID][r.RunID] = true
	}
}

func (a *costAcc) addFacts(f TaskFacts) {
	if f.Outcome == OutcomeMerged {
		a.out.Merged++
		group(a.byProject, f.Project).Merged++
	}
	if t := a.tasks[f.TaskID]; t != nil {
		t.Outcome, t.Runs = f.Outcome, f.Runs
	}
}

// top is the CostTopTasks tasks by API equivalent, ties by task id, with their share of the fee.
func (a *costAcc) top(part func(float64) *float64) []CostTask {
	out := make([]CostTask, 0, len(a.tasks))
	for id, t := range a.tasks {
		if t.Runs == 0 {
			t.Runs = len(a.runs[id])
		}
		t.PaidUSD = part(t.APIUSD)
		out = append(out, *t)
	}
	slices.SortFunc(out, func(x, y CostTask) int {
		return cmp.Or(cmp.Compare(y.APIUSD, x.APIUSD), cmp.Compare(x.TaskID, y.TaskID))
	})
	return out[:min(len(out), CostTopTasks)]
}

func addKind(g *CostGroup, k TokenKind, tokens int64, usd float64) {
	for i := range g.Kinds {
		if g.Kinds[i].Kind == k {
			g.Kinds[i].Tokens += tokens
			g.Kinds[i].APIUSD += usd
			return
		}
	}
	g.Kinds = append(g.Kinds, KindCost{Kind: k, Tokens: tokens, APIUSD: usd})
}

func costGroups(by map[string]*CostGroup, part func(float64) *float64) []CostGroup {
	out := make([]CostGroup, 0, len(by))
	for _, g := range by {
		g.PaidUSD = part(g.APIUSD)
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b CostGroup) int {
		return cmp.Or(cmp.Compare(b.APIUSD, a.APIUSD), cmp.Compare(b.Tokens, a.Tokens), cmp.Compare(a.Key, b.Key))
	})
	return out
}

// kindSplit is a priced row's USD split over the kinds of TokenKinds by the list price of its day, scaled to add up
// to the row's USD; by the billable weights when no price is configured any more. An unpriced row splits to 0.
func kindSplit(t CostTable, r TokenRow) [4]float64 {
	var out [4]float64
	if r.USD == nil {
		return out
	}
	var raw [4]float64
	var sum float64
	if p, ok := t.PriceAt(r.Model, r.At); ok {
		for i, k := range TokenKinds {
			raw[i] = float64(k.Of(r.Count)) * k.priceOf(p)
			sum += raw[i]
		}
	}
	if sum <= 0 {
		w := ListPrice{Input: float64(weightInput), CacheWrite: float64(weightCacheCreation),
			CacheRead: float64(weightCacheRead), Output: float64(weightOutput)}
		for i, k := range TokenKinds {
			raw[i] = float64(k.Of(r.Count)) * k.priceOf(w)
			sum += raw[i]
		}
	}
	if sum <= 0 {
		return out
	}
	for i := range raw {
		out[i] = *r.USD * raw[i] / sum
	}
	return out
}

// costSeries is the API equivalent by model and the prorated fee times share in every bucket of s.
func costSeries(s Span, rows []TokenRow, subs []Subscription, share float64) []CostPoint {
	var out []CostPoint
	for _, b := range s.Buckets() {
		sc := s.In(b)
		pt := CostPoint{Start: b}
		by := map[string]float64{}
		for _, r := range rows {
			if r.USD != nil && sc.has(r.At) {
				pt.APIUSD += *r.USD
				by[r.Model] += *r.USD
			}
		}
		for _, m := range slices.Sorted(maps.Keys(by)) {
			pt.ByModel = append(pt.ByModel, BucketSpend{Model: m, APIUSD: by[m]})
		}
		from, to := sc.Span()
		if p := PaidUSD(subs, from, to, s.loc()); p != nil {
			pt.PaidUSD = ptr(*p * share)
		}
		out = append(out, pt)
	}
	return out
}
