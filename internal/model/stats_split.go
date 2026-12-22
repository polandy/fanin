package model

import "cmp"

// The split of the merged-PR figures by worker model and size class (SCENARIOS SF-62).

// sizeUnknown is the size key of a task without a task row.
const sizeUnknown = "unknown"

// RunShare is what one run adds to the model split.
type RunShare struct {
	// Model is the run's model; empty when the run booked no tokens or none that names one.
	Model  string
	Tokens int64
	// USDEq is nil when a ledger row of the run is unpriced.
	USDEq *float64
}

// splits marks the measures that break down by worker model and size class.
func (m Measure) splits() bool {
	return m == MeasureTokensPerMerge || m == MeasureFirstReview || m == MeasureRunsPerMerge
}

// booked reports whether the run names a model or booked tokens, so it belongs to the split.
func (r RunShare) booked() bool { return r.Model != "" || r.Tokens > 0 }

func (r RunShare) model() string { return cmp.Or(r.Model, TokenModelUnknown) }

// startModel is the model the task started on: that of its first run that names one.
func (f TaskFacts) startModel() string {
	for _, r := range f.RunShares {
		if r.Model != "" {
			return r.Model
		}
	}
	return TokenModelUnknown
}

// onModels is the task once per model it ran on, holding only the tokens of that model's runs.
func (f TaskFacts) onModels() map[string]TaskFacts {
	out := map[string]TaskFacts{}
	unpriced := map[string]bool{}
	usd := map[string]float64{}
	for _, r := range f.RunShares {
		if !r.booked() {
			continue
		}
		k := r.model()
		t, ok := out[k]
		if !ok {
			t = f
			t.BillableTokens = 0
		}
		t.BillableTokens += r.Tokens
		if r.USDEq == nil {
			unpriced[k] = true
		} else {
			usd[k] += *r.USDEq
		}
		out[k] = t
	}
	for k, t := range out {
		t.USDEq = nil
		if !unpriced[k] {
			t.USDEq = ptr(usd[k])
		}
		out[k] = t
	}
	return out
}

// byModelTasks groups the tasks of sc for the model split of m: tokens go to the model of the run that booked them,
// the other figures to the model the task started on.
func byModelTasks(m Measure, tasks []TaskFacts, sc Scope, part func(string) *Data) {
	for _, t := range tasks {
		if t.FinishedAt.IsZero() || !sc.has(t.FinishedAt) {
			continue
		}
		if m != MeasureTokensPerMerge {
			p := part(t.startModel())
			p.Tasks = append(p.Tasks, t)
			continue
		}
		for k, share := range t.onModels() {
			p := part(k)
			p.Tasks = append(p.Tasks, share)
		}
	}
}
