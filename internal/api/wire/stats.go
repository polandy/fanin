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
	// Status is ok, missed, regressed, too_little_data or not_judged (SCENARIOS SF-28, SF-72).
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
	// Projects is the project set asked for; empty means all, and Project is its one member, else empty.
	Projects []string `json:"projects"`
	// TZ is the IANA time zone that aligns today, days, weeks and months.
	TZ string `json:"tz"`
	// DataFrom is the first day of the token ledger when the window starts before it (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
	// CoveredFrom is when tasks started to carry found_by, when the window starts before it (SCENARIOS SF-104).
	CoveredFrom *time.Time `json:"covered_from,omitempty"`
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
	// Bucket is hour, day, week or month (SCENARIOS SF-52).
	Bucket string       `json:"bucket"`
	From   time.Time    `json:"from"`
	To     time.Time    `json:"to"`
	Points []StatsPoint `json:"points"`
	// Markers are the change markers inside the window, oldest first (SCENARIOS SF-38).
	Markers []StatsMarker `json:"markers"`
	// Projects is the project set asked for; empty means all, and Project is its one member, else empty.
	Projects []string `json:"projects"`
	// TZ is the IANA time zone that aligns today, days, weeks and months.
	TZ string `json:"tz"`
	// DataFrom is the first day of the token ledger when the window starts before it (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
	// CoveredFrom is when tasks started to carry found_by, when the window starts before it (SCENARIOS SF-104).
	CoveredFrom *time.Time `json:"covered_from,omitempty"`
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
	// Projects is the project set asked for; empty means all, and Project is its one member, else empty.
	Projects []string `json:"projects"`
	// TZ is the IANA time zone that aligns today, days, weeks and months.
	TZ string `json:"tz"`
	// DataFrom is the first day of the token ledger when the window starts before it (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
	// CoveredFrom is when tasks started to carry found_by, when the window starts before it (SCENARIOS SF-104).
	CoveredFrom *time.Time `json:"covered_from,omitempty"`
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
	// Projects is the project set asked for; empty means all, and Project is its one member, else empty.
	Projects []string `json:"projects"`
	// TZ is the IANA time zone that aligns today, days, weeks and months.
	TZ string `json:"tz"`
	// DataFrom is the first day of the token ledger when the window starts before it (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
}

// StatsCoverage is how many candidate rows a measure could use over the health window.
type StatsCoverage struct {
	Metric   string   `json:"metric"`
	Samples  int      `json:"samples"`
	Coverage *float64 `json:"coverage"`
}

// StatsGap is one reason the numbers may be incomplete with the rows it affects.
type StatsGap struct {
	// Kind is stale_facts, events_behind, legacy_facts, unpriced_tokens, no_capacity, no_prices or busy_unknown.
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
}

// StatsView is what the full Stats view shows, in one answer: the summary, the health and the view's breakdowns,
// each equal to its own route's answer (SCENARIOS SF-44).
type StatsView struct {
	Summary    StatsSummary     `json:"summary"`
	Health     StatsHealth      `json:"health"`
	Breakdowns []StatsBreakdown `json:"breakdowns"`
	// TokenCost is the answer of GET /api/v1/stats/token-cost for the view's range.
	TokenCost StatsTokenCost `json:"token_cost"`
	// Cost is the answer of GET /api/v1/stats/cost for the view's window (SCENARIOS SF-56).
	Cost StatsCost `json:"cost"`
	// DataFrom is the first day of the token ledger, absent while it is empty (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
}

// StatsCacheLoss is the runs whose idle waits (owner question, CI wait, backoff) outlived the prompt cache TTL over a
// range, and an estimate of the extra cost (SCENARIOS SF-47).
type StatsCacheLoss struct {
	Range   string    `json:"range"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Project string    `json:"project"`
	// RunsWithWaits counts the runs with an idle wait; RunsLost those with a wait longer than their kind's TTL.
	RunsWithWaits int   `json:"runs_with_waits"`
	RunsLost      int   `json:"runs_lost"`
	Waits         int   `json:"waits"`
	Lost          int   `json:"lost"`
	WaitSeconds   int64 `json:"wait_seconds"`
	// ByKind counts the lost waits by kind: owner, ci, backoff.
	ByKind map[string]int `json:"by_kind"`
	// USDEq is the estimated extra cost of the lost waits; Unpriced counts the lost runs it leaves out.
	USDEq    float64 `json:"usd_eq"`
	Unpriced int     `json:"unpriced"`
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

// StatsMarker is a change marker: a release, a behaviour config change or a manual note (SCENARIOS SF-38).
type StatsMarker struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	// Kind is release, config or manual.
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// StatsMarkers is the answer of GET /api/v1/stats/markers, oldest first.
type StatsMarkers struct {
	Markers []StatsMarker `json:"markers"`
}

// StatsMarkerRequest is the body of POST /api/v1/stats/markers; the time is RFC 3339 and defaults to now, the kind to manual.
type StatsMarkerRequest struct {
	At    string `json:"at"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// StatsCompareWindow is one side of a compare: the span (from, to].
type StatsCompareWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// StatsCompareSide is a measure on one side of a marker.
type StatsCompareSide struct {
	// Value is null when the side has no sample for a ratio, percentile or mean.
	Value   *float64 `json:"value"`
	Samples int      `json:"samples"`
	// USDEq is the list-price equivalent beside a token measure; null where it is unknown.
	USDEq *float64 `json:"usd_eq"`
}

// StatsCompareMetric is a measure before and after the marker (SCENARIOS SF-39).
type StatsCompareMetric struct {
	Metric        string           `json:"metric"`
	Unit          string           `json:"unit"`
	LowerIsBetter bool             `json:"lower_is_better"`
	Before        StatsCompareSide `json:"before"`
	After         StatsCompareSide `json:"after"`
	// Change is (after - before) / |before|; null when a side is too small or before is 0.
	Change *float64 `json:"change"`
	// TooLittleData is set when a side has no value or fewer samples than the configured minimum.
	TooLittleData bool `json:"too_little_data"`
}

// StatsCompareProject is how many tasks of a project finished on each side: the project mix.
type StatsCompareProject struct {
	Project string `json:"project"`
	Before  int    `json:"before"`
	After   int    `json:"after"`
}

// StatsCompare is every measure before and after a marker over two windows of equal length.
type StatsCompare struct {
	Marker StatsMarker `json:"marker"`
	// Window is the requested span; SpanSeconds is the span used, shorter for a marker younger than the window.
	Window      string                `json:"window"`
	SpanSeconds int64                 `json:"span_seconds"`
	Project     string                `json:"project"`
	MinSample   int                   `json:"min_sample"`
	Before      StatsCompareWindow    `json:"before"`
	After       StatsCompareWindow    `json:"after"`
	Metrics     []StatsCompareMetric  `json:"metrics"`
	Projects    []StatsCompareProject `json:"projects"`
}

// StatsAfterWindowEdge is the overlap window of one after-edge: the time from the parent's first green gate verdict to
// its merge (SCENARIOS SF-42).
type StatsAfterWindowEdge struct {
	Project string `json:"project"`
	Child   string `json:"child"`
	Parent  string `json:"parent"`
	// Status is merged, outside (the parent merged outside fanin) or no_green (merged with no green verdict); only a
	// merged edge has a window.
	Status   string     `json:"status"`
	GreenAt  *time.Time `json:"green_at,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	// WindowSeconds is the window; CoveredSeconds the part of it in which another task was ready or a PR lane was free.
	WindowSeconds  int64 `json:"window_seconds"`
	CoveredSeconds int64 `json:"covered_seconds"`
	// HeadChanged says the parent's head moved after the green verdict.
	HeadChanged bool `json:"head_changed"`
	// OtherReady and LaneFree say another ready task or a free PR lane existed at some time in the window.
	OtherReady bool `json:"other_ready"`
	LaneFree   bool `json:"lane_free"`
}

// StatsAfterWindowProject adds up the edges of a project.
type StatsAfterWindowProject struct {
	Project string `json:"project"`
	// Edges counts every row; Windows those with a window.
	Edges   int `json:"edges"`
	Windows int `json:"windows"`
	// GrossSeconds is the sum of the windows, UncoveredSeconds the part no other ready work covered.
	GrossSeconds     int64 `json:"gross_seconds"`
	UncoveredSeconds int64 `json:"uncovered_seconds"`
	// The same two sums over the parents whose head did not change after the green verdict.
	UnchangedGrossSeconds     int64 `json:"unchanged_gross_seconds"`
	UnchangedUncoveredSeconds int64 `json:"unchanged_uncovered_seconds"`
}

// StatsAfterWindows is the answer of GET /api/v1/stats/after-windows: the edges whose parent ended after the child
// existed and the sums per project.
type StatsAfterWindows struct {
	Since    time.Time                 `json:"since"`
	To       time.Time                 `json:"to"`
	Project  string                    `json:"project,omitempty"`
	Edges    []StatsAfterWindowEdge    `json:"edges"`
	Projects []StatsAfterWindowProject `json:"projects"`
}

// StatsLessons is the lessons memory of every project, or of the one asked for (SCENARIOS RC-14).
type StatsLessons struct {
	Project  string           `json:"project"`
	Projects []LessonsProject `json:"projects"`
}

// LessonsProject is one project's lessons memory: its entries most-hit first, the characters they take in a
// prompt and what the memory did with the lessons it was given, per outcome.
type LessonsProject struct {
	Project string         `json:"project"`
	Chars   int            `json:"chars"`
	Entries []LessonEntry  `json:"entries"`
	Counts  map[string]int `json:"counts"`
}

// LessonEntry is one entry of a lessons memory with its provenance.
type LessonEntry struct {
	ID       int64     `json:"id"`
	Cause    string    `json:"cause"`
	Rule     string    `json:"rule"`
	Why      string    `json:"why,omitempty"`
	Bad      string    `json:"bad,omitempty"`
	Good     string    `json:"good,omitempty"`
	Trigger  string    `json:"trigger,omitempty"`
	Check    string    `json:"check,omitempty"`
	TaskID   string    `json:"task_id"`
	PR       int       `json:"pr"`
	MergedAt time.Time `json:"merged_at"`
	Hits     int       `json:"hits"`
	LastHit  time.Time `json:"last_hit"`
}

// StatsLearnTask is one learn task: the red cause that queued it, the count before and the reds of the cause after its
// merge (SCENARIOS LR-9).
type StatsLearnTask struct {
	Task    string `json:"task"`
	Project string `json:"project"`
	Cause   string `json:"cause"`
	State   string `json:"state"`
	// PR is the task's pull request; 0 before it has one.
	PR int `json:"pr"`
	// Before is the count of red verdicts of Cause that queued the task; Threshold is the learn.threshold then.
	Before    int `json:"before"`
	Threshold int `json:"threshold"`
	// WindowSeconds is the window the counts span.
	WindowSeconds int64 `json:"window_seconds"`
	// After counts the reds of Cause from the merge on, at most one window; null before the merge.
	After *int `json:"after"`
	// Dropped counts the evidence excerpts left out because they still looked like a secret.
	Dropped     int        `json:"dropped"`
	CreatedAt   time.Time  `json:"created_at"`
	MergeCommit string     `json:"merge_commit,omitempty"`
	MergedAt    *time.Time `json:"merged_at,omitempty"`
	// Kind is fix, follow_up, revert or check; Parent is the learn task a follow-up or revert answers.
	Kind   string `json:"kind"`
	Parent string `json:"parent,omitempty"`
	// Verdict is effective, ineffective or inconclusive once the merged fix was evaluated; empty before (LR-11).
	Verdict string `json:"verdict,omitempty"`
}

// StatsLearn is the answer of GET /api/v1/stats/learn: the learn tasks, newest first.
type StatsLearn struct {
	Project string           `json:"project,omitempty"`
	Tasks   []StatsLearnTask `json:"tasks"`
}
