package config

// Budgets bound a run and a task (C-BUDGET).
type Budgets struct {
	FixRoundsPerRun int   `yaml:"fix_rounds_per_run"`
	RolloverPct     int   `yaml:"rollover_pct"`
	MaxTokensPerRun int64 `yaml:"max_tokens_per_run"`
	MaxRunsPerTask  int   `yaml:"max_runs_per_task"`
	// ColdHandoverTokens is the smallest last context that a gate red after a wait past the cache TTL hands over to a
	// fresh run instead of nudging the cold session; 0 turns it off (SCENARIOS AW-64).
	ColdHandoverTokens int64 `yaml:"cold_handover_tokens"`
	// State bounds how long a task may sit in one phase of its state without progress (SCENARIOS WD-28).
	State StateBudgets `yaml:"state"`
}

// StateBudgets are the progress budgets per task phase; the schema fills them, zero (tests only) turns one off (SCENARIOS WD-28).
type StateBudgets struct {
	Reported    Duration `yaml:"reported"`
	GateRead    Duration `yaml:"gate_read"`
	ReviewStart Duration `yaml:"review_start"`
	CIPending   Duration `yaml:"ci_pending"`
	// CIBacklog bounds a head whose check runs all wait for a runner (SCENARIOS WD-33).
	CIBacklog     Duration `yaml:"ci_backlog"`
	QueuedBlocked Duration `yaml:"queued_blocked"`
	OwnerReminder Duration `yaml:"owner_reminder"`
}
