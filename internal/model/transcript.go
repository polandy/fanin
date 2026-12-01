package model

import "fmt"

// perMillion is the token count a Price is quoted for.
const perMillion = 1_000_000

// Price is a model's list price in USD per million tokens of each kind (SCENARIOS OB-9).
type Price struct {
	Input      float64
	CacheWrite float64
	CacheRead  float64
	Output     float64
}

// USD is the USD-equivalent of c at price p.
func (c TokenCount) USD(p Price) float64 {
	return (float64(c.Input)*p.Input + float64(c.CacheCreation)*p.CacheWrite + float64(c.CacheRead)*p.CacheRead +
		float64(c.Output)*p.Output) / perMillion
}

// Transcript is a cumulative reading of a worker session's Claude Code transcript (SCENARIOS OB-8).
type Transcript struct {
	// Session names the transcript; a new session of the same run counts from zero.
	Session string
	Groups  []TranscriptGroup
}

// TranscriptGroup is the calls of one model on the main thread or in subagents.
type TranscriptGroup struct {
	Model    string
	Subagent bool
	// Calls counts the model calls, LateCalls those whose context reached the rollover threshold.
	Calls     int64
	LateCalls int64
	TokenCount
}

// Validate refuses a reading without a session or model, negative counts, more late calls than calls and a
// model listed twice for the same thread.
func (t Transcript) Validate() error {
	if t.Session == "" {
		return fmt.Errorf("%w: transcript without a session; send the transcript file name", ErrInvalidUsage)
	}
	type key struct {
		model string
		sub   bool
	}
	seen := map[key]bool{}
	for _, g := range t.Groups {
		if g.Model == "" {
			return fmt.Errorf("%w: transcript group without a model; send each call's model", ErrInvalidUsage)
		}
		if g.Calls < 0 || g.LateCalls < 0 || g.Input < 0 || g.CacheCreation < 0 || g.CacheRead < 0 || g.Output < 0 {
			return fmt.Errorf("%w: transcript group %q has a negative count; send counts of 0 or more",
				ErrInvalidUsage, g.Model)
		}
		if g.LateCalls > g.Calls {
			return fmt.Errorf("%w: transcript group %q has %d late of %d calls; late calls are a part of calls",
				ErrInvalidUsage, g.Model, g.LateCalls, g.Calls)
		}
		k := key{g.Model, g.Subagent}
		if seen[k] {
			return fmt.Errorf("%w: transcript group %q (subagent %t) twice; send one group per model and thread",
				ErrInvalidUsage, g.Model, g.Subagent)
		}
		seen[k] = true
	}
	return nil
}

// ReviewVerdict is a task's first review answer (SCENARIOS OB-10).
type ReviewVerdict string

// The first-review verdicts.
const (
	ReviewReady    ReviewVerdict = "ready"
	ReviewNotReady ReviewVerdict = "not_ready"
)

// Valid reports whether v is a known verdict.
func (v ReviewVerdict) Valid() bool { return v == ReviewReady || v == ReviewNotReady }

// TaskQuality is a task's quality record: its first review, its fix rounds (CI, conflict and review nudges) and
// its red CI runs (SCENARIOS OB-10).
type TaskQuality struct {
	// FirstReview is empty until the first review answers.
	FirstReview ReviewVerdict
	FixRounds   int
	RedCI       int
}

// TaskTokens is one task's tokens per model over all phases, with its PR and quality record (SCENARIOS OB-9).
type TaskTokens struct {
	Project string
	TaskID  TaskID
	Title   string
	Shape   Shape
	// PR is 0 while the task has none.
	PR int
	// ByModel has one total per model; its Phase is empty.
	ByModel []TokenTotal
	Quality TaskQuality
}
