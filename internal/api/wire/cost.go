package wire

import "time"

// StatsKindCost is the tokens of one kind and their API list-price equivalent.
type StatsKindCost struct {
	Kind   string  `json:"kind"`
	Tokens int64   `json:"tokens"`
	APIUSD float64 `json:"api_usd"`
}

// StatsCostGroup is the cost of one project or model.
type StatsCostGroup struct {
	Key    string  `json:"key"`
	APIUSD float64 `json:"api_usd"`
	// PaidUSD is the group's share of the paid fee by API equivalent; absent without a fee.
	PaidUSD        *float64        `json:"paid_usd,omitempty"`
	Tokens         int64           `json:"tokens"`
	UnpricedTokens int64           `json:"unpriced_tokens"`
	Kinds          []StatsKindCost `json:"kinds"`
	Merged         int             `json:"merged"`
}

// StatsCostTask is one task's cost in the window, merged or not.
type StatsCostTask struct {
	TaskID  string   `json:"task_id"`
	Project string   `json:"project"`
	URL     string   `json:"url"`
	APIUSD  float64  `json:"api_usd"`
	PaidUSD *float64 `json:"paid_usd,omitempty"`
	Tokens  int64    `json:"tokens"`
	Runs    int      `json:"runs"`
	// Outcome is the outcome of a task that finished in the window, else empty.
	Outcome string `json:"outcome"`
}

// StatsModelUSD is the API equivalent of one model in a bucket.
type StatsModelUSD struct {
	Model  string  `json:"model"`
	APIUSD float64 `json:"api_usd"`
}

// StatsCostPoint is one bucket of the cost series.
type StatsCostPoint struct {
	Start   time.Time       `json:"start"`
	APIUSD  float64         `json:"api_usd"`
	ByModel []StatsModelUSD `json:"by_model"`
	PaidUSD *float64        `json:"paid_usd,omitempty"`
}

// StatsPrice is one configured list price in USD per million tokens, with the day it was last checked.
type StatsPrice struct {
	Model      string  `json:"model"`
	From       string  `json:"from"`
	Input      float64 `json:"input"`
	CacheWrite float64 `json:"cache_write"`
	CacheRead  float64 `json:"cache_read"`
	Output     float64 `json:"output"`
	// Checked is the day the price was last checked against the provider (YYYY-MM-DD); empty when not recorded.
	Checked string `json:"checked"`
}

// StatsSubscription is one configured monthly fee from its day on.
type StatsSubscription struct {
	From       string  `json:"from"`
	MonthlyUSD float64 `json:"monthly_usd"`
}

// StatsUsageWindow is one window of a live usage reading.
type StatsUsageWindow struct {
	Name     string    `json:"name"`
	UsedPct  float64   `json:"used_pct"`
	ResetsAt time.Time `json:"resets_at"`
	Model    string    `json:"model,omitempty"`
}

// StatsUsage is the scheduler's last usage reading of one worker kind; unknown when it gave none, never a meter.
type StatsUsage struct {
	Kind    string             `json:"kind"`
	At      time.Time          `json:"at"`
	Unknown bool               `json:"unknown"`
	Windows []StatsUsageWindow `json:"windows"`
}

// StatsCost is the answer of GET /api/v1/stats/cost: the prorated subscription fee (real spend) against the API
// list-price equivalent of the tokens (hypothetical) (SCENARIOS SF-56 to SF-58).
type StatsCost struct {
	Range    string     `json:"range"`
	From     time.Time  `json:"from"`
	To       time.Time  `json:"to"`
	Project  string     `json:"project"`
	Projects []string   `json:"projects"`
	TZ       string     `json:"tz"`
	Bucket   string     `json:"bucket"`
	DataFrom *time.Time `json:"data_from,omitempty"`
	// PaidUSD is absent without a configured fee, never 0.
	PaidUSD *float64 `json:"paid_usd,omitempty"`
	APIUSD  float64  `json:"api_usd"`
	// Factor is api_usd over paid_usd; absent without a fee.
	Factor         *float64 `json:"factor,omitempty"`
	Tokens         int64    `json:"tokens"`
	UnpricedTokens int64    `json:"unpriced_tokens"`
	Rows           int      `json:"rows"`
	UnpricedRows   int      `json:"unpriced_rows"`
	Merged         int      `json:"merged"`
	// PaidPerMerge and APIPerMerge are absent without a merge.
	PaidPerMerge *float64            `json:"paid_per_merge,omitempty"`
	APIPerMerge  *float64            `json:"api_per_merge,omitempty"`
	ByProject    []StatsCostGroup    `json:"by_project"`
	ByModel      []StatsCostGroup    `json:"by_model"`
	ByKind       []StatsKindCost     `json:"by_kind"`
	Top          []StatsCostTask     `json:"top"`
	Series       []StatsCostPoint    `json:"series"`
	Prices       []StatsPrice        `json:"prices"`
	Subscription []StatsSubscription `json:"subscription"`
	// EveryProject is the billable tokens of each project in the window, whatever the project set.
	EveryProject []StatsProjectTokens `json:"every_project"`
	// Limits are the live usage readings per worker kind with usage configured; absent when none is.
	Limits []StatsUsage `json:"limits,omitempty"`
}

// StatsProjectTokens is the billable tokens of one project in the window.
type StatsProjectTokens struct {
	Project string `json:"project"`
	Tokens  int64  `json:"tokens"`
}
