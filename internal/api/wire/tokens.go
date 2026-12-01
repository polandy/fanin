package wire

// TokenTotal is the tokens of one project, task shape, model and phase. Billable weights cache creation 1.25, cache
// read 0.1 and output 5 against uncached input; Missing counts usage readings that never came, not zero tokens.
type TokenTotal struct {
	Project       string `json:"project"`
	Shape         string `json:"shape"`
	Model         string `json:"model"`
	Phase         string `json:"phase"`
	Calls         int    `json:"calls"`
	Missing       int    `json:"missing"`
	Input         int64  `json:"input"`
	CacheCreation int64  `json:"cache_creation"`
	CacheRead     int64  `json:"cache_read"`
	Output        int64  `json:"output"`
	Billable      int64  `json:"billable"`
	// ModelCalls counts the model calls a worker transcript reported; LateCalls are those past the rollover
	// threshold (SCENARIOS OB-8).
	ModelCalls int64 `json:"model_calls"`
	LateCalls  int64 `json:"late_calls"`
	// Subagent is the part of all four token kinds that subagents used.
	Subagent int64 `json:"subagent"`
	// USDEq is the list-price equivalent in USD; null when the model has no configured price (SCENARIOS OB-9).
	USDEq *float64 `json:"usd_eq"`
}

// TaskTokens is one task's tokens per model with its PR and quality record (SCENARIOS OB-9, OB-10).
type TaskTokens struct {
	Project string `json:"project"`
	TaskID  string `json:"task_id"`
	Title   string `json:"title"`
	Shape   string `json:"shape"`
	// PR is the task's PR number; 0 when it has none.
	PR     int          `json:"pr"`
	Models []TokenTotal `json:"models"`
	// USDEq sums the models' USD-eq; null when Unpriced names a model without a price.
	USDEq    *float64 `json:"usd_eq"`
	Unpriced []string `json:"unpriced"`
	// FirstReview is the first review verdict, ready or not_ready; empty before the first review.
	FirstReview string `json:"first_review"`
	FixRounds   int    `json:"fix_rounds"`
	RedCI       int    `json:"red_ci"`
}
