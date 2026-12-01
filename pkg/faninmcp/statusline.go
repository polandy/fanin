package faninmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// ErrStatusLine is a status-line input that is no JSON object of Claude Code's status shape.
var ErrStatusLine = errors.New("faninmcp: unreadable status line input")

// pctScale turns a token share into a percentage; a share is capped at it.
const pctScale = 100

// Usage is what a worker's status line sends: its context tokens after the latest response and the context share.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	ContextPct   int   `json:"context_pct"`
	// Transcript is the session's transcript reading; TranscriptUnread says why it could not be read (SCENARIOS OB-8).
	Transcript       *Transcript `json:"transcript,omitempty"`
	TranscriptUnread string      `json:"transcript_unread,omitempty"`
}

// Status is what fanin reads from one status-line input: the usage, the transcript path and the window size.
type Status struct {
	Usage          Usage
	TranscriptPath string
	WindowSize     int64
}

// statusInput is the part of Claude Code's status-line JSON that fanin reads; other fields are ignored.
type statusInput struct {
	TranscriptPath string `json:"transcript_path"`
	ContextWindow  *struct {
		TotalInputTokens  int64    `json:"total_input_tokens"`
		TotalOutputTokens int64    `json:"total_output_tokens"`
		ContextWindowSize int64    `json:"context_window_size"`
		UsedPercentage    *float64 `json:"used_percentage"`
	} `json:"context_window"`
}

// ParseStatusLine reads the JSON Claude Code gives a status-line command; without a context window yet its Usage is
// zero. A null share is computed from the input tokens and the window size; the share is kept to 0 to 100.
func ParseStatusLine(data []byte) (Status, error) {
	var in statusInput
	if err := json.Unmarshal(data, &in); err != nil {
		return Status{}, fmt.Errorf("%w: %w; run worker-usage only as Claude Code's statusLine command",
			ErrStatusLine, err)
	}
	cw := in.ContextWindow
	if cw == nil {
		return Status{TranscriptPath: in.TranscriptPath}, nil
	}
	u := Usage{InputTokens: cw.TotalInputTokens, OutputTokens: cw.TotalOutputTokens}
	switch {
	case cw.UsedPercentage != nil:
		u.ContextPct = int(math.Round(*cw.UsedPercentage))
	case cw.ContextWindowSize > 0:
		u.ContextPct = int(math.Round(float64(cw.TotalInputTokens) * pctScale / float64(cw.ContextWindowSize)))
	}
	u.ContextPct = min(max(u.ContextPct, 0), pctScale)
	return Status{Usage: u, TranscriptPath: in.TranscriptPath, WindowSize: cw.ContextWindowSize}, nil
}
