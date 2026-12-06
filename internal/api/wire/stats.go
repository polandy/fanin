package wire

import "time"

// StatsMetric is one measure over a range with the same span before it (SCENARIOS SF-19).
type StatsMetric struct {
	Metric string `json:"metric"`
	// Unit is count, seconds, ratio, tokens or slots (mean slots held).
	Unit string `json:"unit"`
	// Value is null when the range has no sample for a ratio, percentile or mean.
	Value    *float64 `json:"value"`
	Previous *float64 `json:"previous"`
	Samples  int      `json:"samples"`
	// Coverage is the share of candidate rows that yielded a sample; null without candidates.
	Coverage *float64 `json:"coverage"`
	// USDEq is the list-price equivalent beside a token measure; null when a row is unpriced or the measure has none.
	USDEq         *float64 `json:"usd_eq"`
	LowerIsBetter bool     `json:"lower_is_better"`
	// TargetMin and TargetMax are the configured bound; null where a side is open or the measure has no target.
	TargetMin *float64 `json:"target_min"`
	TargetMax *float64 `json:"target_max"`
	// Status is ok, missed, regressed or too_little_data (SCENARIOS SF-28).
	Status string `json:"status"`
	// Regressed is set when the value got worse than the previous window past the configured rule.
	Regressed bool `json:"regressed"`
	// Change is (value - previous) / |previous|; null without a comparable previous value.
	Change *float64 `json:"change"`
}

// StatsSLE is the service level expectation of cycle time: Percentile of the merged tasks merge within TargetSeconds.
type StatsSLE struct {
	Percentile    float64  `json:"percentile"`
	TargetSeconds *float64 `json:"target_seconds"`
	// ObservedSeconds is the cycle time at Percentile over the range; null without samples.
	ObservedSeconds *float64 `json:"observed_seconds"`
	// WithinTarget is the share of merged tasks within the target.
	WithinTarget *float64 `json:"within_target"`
	Samples      int      `json:"samples"`
	// Met is null when the target or the observation is unknown.
	Met *bool `json:"met"`
}

// StatsSummary is every measure over the rolling window (from, to] (SCENARIOS SF-18, SF-19).
type StatsSummary struct {
	Range   string        `json:"range"`
	From    time.Time     `json:"from"`
	To      time.Time     `json:"to"`
	Project string        `json:"project"`
	Metrics []StatsMetric `json:"metrics"`
	SLE     StatsSLE      `json:"sle"`
}

// StatsPoint is one bucket of a series; Start is the bucket's UTC start, the first one clipped to the window.
type StatsPoint struct {
	Start   time.Time `json:"start"`
	Value   *float64  `json:"value"`
	Samples int       `json:"samples"`
	USDEq   *float64  `json:"usd_eq"`
}

// StatsSeries is one measure per hour (ranges up to 2d) or per UTC day (SCENARIOS SF-20).
type StatsSeries struct {
	Metric  string `json:"metric"`
	Unit    string `json:"unit"`
	Range   string `json:"range"`
	Project string `json:"project"`
	// Bucket is hour or day.
	Bucket string       `json:"bucket"`
	From   time.Time    `json:"from"`
	To     time.Time    `json:"to"`
	Points []StatsPoint `json:"points"`
}

// StatsGroup is one measure for one project, host or model.
type StatsGroup struct {
	Key      string   `json:"key"`
	Value    *float64 `json:"value"`
	Samples  int      `json:"samples"`
	Coverage *float64 `json:"coverage"`
	USDEq    *float64 `json:"usd_eq"`
}

// StatsBreakdown is one measure split by a dimension, groups sorted by key (SCENARIOS SF-21).
type StatsBreakdown struct {
	Metric  string       `json:"metric"`
	Unit    string       `json:"unit"`
	By      string       `json:"by"`
	Range   string       `json:"range"`
	Project string       `json:"project"`
	From    time.Time    `json:"from"`
	To      time.Time    `json:"to"`
	Groups  []StatsGroup `json:"groups"`
}

// StatsTask is one task's part of a measure; an empty TaskID holds ledger rows booked without a task.
type StatsTask struct {
	TaskID  string `json:"task_id"`
	Project string `json:"project"`
	// URL is the task page in the web UI; empty without a task.
	URL     string   `json:"url"`
	Value   *float64 `json:"value"`
	Samples int      `json:"samples"`
	USDEq   *float64 `json:"usd_eq"`
}

// StatsTasks is the drill-down behind a measure, worst first; the samples add up to the measure's (SCENARIOS SF-22).
type StatsTasks struct {
	Metric  string `json:"metric"`
	Unit    string `json:"unit"`
	Range   string `json:"range"`
	Project string `json:"project"`
	// From and To are the window, narrowed to the bucket when one was asked for.
	From  time.Time   `json:"from"`
	To    time.Time   `json:"to"`
	Tasks []StatsTask `json:"tasks"`
}

// StatsCoverage is how many candidate rows a measure could use over the health window.
type StatsCoverage struct {
	Metric   string   `json:"metric"`
	Samples  int      `json:"samples"`
	Coverage *float64 `json:"coverage"`
}

// StatsGap is one reason the numbers may be incomplete with the rows it affects.
type StatsGap struct {
	// Kind is stale_facts, events_behind, legacy_facts, unpriced_tokens or no_capacity.
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
}

// StatsHealth is how far the stats reach and what they miss over the last 30 days (SCENARIOS SF-23).
type StatsHealth struct {
	// LastSeq is the newest event the facts include; EventSeq the newest event; Behind their difference.
	LastSeq  int64 `json:"last_seq"`
	EventSeq int64 `json:"event_seq"`
	Behind   int64 `json:"behind"`
	// FactsVersion is the version the facts were derived with; WantVersion the one this fanind derives.
	FactsVersion int `json:"facts_version"`
	WantVersion  int `json:"want_version"`
	// CompactedTo is the first instant still kept hourly; SlotHorizon the time slot hours reach. Both are zero
	// before the first rollup.
	CompactedTo time.Time       `json:"compacted_to"`
	SlotHorizon time.Time       `json:"slot_horizon"`
	From        time.Time       `json:"from"`
	To          time.Time       `json:"to"`
	Coverage    []StatsCoverage `json:"coverage"`
	Gaps        []StatsGap      `json:"gaps"`
}
