package wire

import "time"

// StatsTokenStat is the billable tokens of the merged PRs of one group; Median and P90 are per PR.
type StatsTokenStat struct {
	PRs    int     `json:"prs"`
	Total  int64   `json:"total"`
	Median float64 `json:"median"`
	P90    float64 `json:"p90"`
}

// StatsTokenGroup is the StatsTokenStat of one project or model.
type StatsTokenGroup struct {
	Key    string  `json:"key"`
	PRs    int     `json:"prs"`
	Total  int64   `json:"total"`
	Median float64 `json:"median"`
	P90    float64 `json:"p90"`
}

// StatsSonnetCandidate is a merged task that ran mostly on opus with no fix round and a small diff.
type StatsSonnetCandidate struct {
	TaskID    string `json:"task_id"`
	Project   string `json:"project"`
	Model     string `json:"model"`
	Tokens    int64  `json:"tokens"`
	DiffLines int64  `json:"diff_lines"`
}

// StatsTokenCost is the token use per merged PR over a range: summed over all runs of the task, per project and per
// model, and the opus merges likely solvable by sonnet (SCENARIOS SF-48 to SF-50).
type StatsTokenCost struct {
	Range   string         `json:"range"`
	From    time.Time      `json:"from"`
	To      time.Time      `json:"to"`
	Project string         `json:"project"`
	Overall StatsTokenStat `json:"overall"`
	// NoTokens counts the merged tasks without token data; they are in no figure.
	NoTokens  int               `json:"no_tokens"`
	ByProject []StatsTokenGroup `json:"by_project"`
	ByModel   []StatsTokenGroup `json:"by_model"`
	// SonnetMaxDiffLines is the configured diff size under which an opus merge without fix rounds is flagged.
	SonnetMaxDiffLines int64                  `json:"sonnet_max_diff_lines"`
	Candidates         []StatsSonnetCandidate `json:"candidates"`
	// Projects is the project set asked for; empty means all, and Project is its one member, else empty.
	Projects []string `json:"projects"`
	// TZ is the IANA time zone that aligns today, days, weeks and months.
	TZ string `json:"tz"`
	// DataFrom is the first day of the token ledger when the window starts before it (SCENARIOS SF-55).
	DataFrom *time.Time `json:"data_from,omitempty"`
}
