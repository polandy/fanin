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

// ModelUSD is the API equivalent of one model.
type ModelUSD struct {
	Model  string
	APIUSD float64
}

// CostPoint is one series bucket: the API equivalent by model and the prorated fee.
type CostPoint struct {
	Start   time.Time
	APIUSD  float64
	ByModel []ModelUSD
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
	var out Cost
	var allAPI float64
	for _, r := range in.All.Tokens {
		if w.Contains(r.At) && r.USD != nil {
			allAPI += *r.USD
		}
	}
	byProject, byModel := map[string]*CostGroup{}, map[string]*CostGroup{}
	kinds := map[TokenKind]*KindCost{}
	tasks := map[TaskID]*CostTask{}
	runs := map[TaskID]map[string]bool{}
	group := func(by map[string]*CostGroup, k string) *CostGroup {
		g := by[k]
		if g == nil {
			g = &CostGroup{Key: k}
			by[k] = g
		}
		return g
	}
	for _, r := range set.Tokens {
		if !w.Contains(r.At) {
			continue
		}
		out.Rows++
		out.Tokens += r.Billable
		p, m := group(byProject, r.Project), group(byModel, r.Model)
		p.Tokens += r.Billable
		m.Tokens += r.Billable
		split := kindSplit(in.Config.Table, r)
		for i, k := range TokenKinds {
			kc := kinds[k]
			if kc == nil {
				kc = &KindCost{Kind: k}
				kinds[k] = kc
			}
			kc.Tokens += k.Of(r.Count)
			kc.APIUSD += split[i]
			addKind(m, k, k.Of(r.Count), split[i])
			addKind(p, k, k.Of(r.Count), split[i])
		}
		if r.USD == nil {
			out.UnpricedRows++
			out.UnpricedTokens += r.Billable
			p.UnpricedTokens += r.Billable
			m.UnpricedTokens += r.Billable
		} else {
			out.APIUSD += *r.USD
			p.APIUSD += *r.USD
			m.APIUSD += *r.USD
		}
		if r.TaskID != "" {
			t := tasks[r.TaskID]
			if t == nil {
				t = &CostTask{TaskID: r.TaskID, Project: r.Project}
				tasks[r.TaskID] = t
				runs[r.TaskID] = map[string]bool{}
			}
			t.Tokens += r.Billable
			if r.USD != nil {
				t.APIUSD += *r.USD
			}
			if r.RunID != "" {
				runs[r.TaskID][r.RunID] = true
			}
		}
	}
	for _, f := range set.Tasks {
		if !w.Contains(f.FinishedAt) {
			continue
		}
		if f.Outcome == OutcomeMerged {
			out.Merged++
			group(byProject, f.Project).Merged++
		}
		if t := tasks[f.TaskID]; t != nil {
			t.Outcome, t.Runs = f.Outcome, f.Runs
		}
	}
	paid := PaidUSD(in.Config.Subscription, w.From, w.To, in.Span.loc())
	share := 1.0
	if len(in.Projects) > 0 && paid != nil {
		if allAPI <= 0 {
			paid = nil
		} else {
			share = out.APIUSD / allAPI
			paid = ptr(*paid * share)
		}
	}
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
	out.ByProject, out.ByModel = costGroups(byProject, part), costGroups(byModel, part)
	for _, k := range TokenKinds {
		if kc := kinds[k]; kc != nil {
			out.ByKind = append(out.ByKind, *kc)
		}
	}
	for id, t := range tasks {
		if t.Runs == 0 {
			t.Runs = len(runs[id])
		}
		t.PaidUSD = part(t.APIUSD)
		out.Top = append(out.Top, *t)
	}
	slices.SortFunc(out.Top, func(a, b CostTask) int {
		return cmp.Or(cmp.Compare(b.APIUSD, a.APIUSD), cmp.Compare(a.TaskID, b.TaskID))
	})
	out.Top = out.Top[:min(len(out.Top), CostTopTasks)]
	out.Series = costSeries(in.Span, set.Tokens, in.Config.Subscription, share)
	return out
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
			pt.ByModel = append(pt.ByModel, ModelUSD{Model: m, APIUSD: by[m]})
		}
		from, to := sc.Span()
		if p := PaidUSD(subs, from, to, s.loc()); p != nil {
			pt.PaidUSD = ptr(*p * share)
		}
		out = append(out, pt)
	}
	return out
}

// UsageWindow is one window of a live usage reading: how much of it is used and when it resets.
type UsageWindow struct {
	Name     string
	UsedPct  float64
	ResetsAt time.Time
	Model    string
}

// UsageReading is the scheduler's last usage reading of one worker kind (SCENARIOS SF-58); Unknown when the
// command gave none, and then Windows is empty.
type UsageReading struct {
	Kind    string
	At      time.Time
	Unknown bool
	Windows []UsageWindow
}
