// Package faninmcp is fanin's worker contract: report types, result.json, client and MCP tools (worker-contract.md).
package faninmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Kind is the outcome a worker reports.
type Kind string

// The report kinds.
const (
	KindDonePR    Kind = "done_pr"
	KindPushed    Kind = "pushed"
	KindCommitted Kind = "committed"
	KindIssue     Kind = "issue"
	KindNothing   Kind = "nothing"
	KindBlocked   Kind = "blocked"
	KindFile      Kind = "file"
)

// Kinds lists every Kind.
var Kinds = []Kind{KindDonePR, KindPushed, KindCommitted, KindIssue, KindNothing, KindBlocked, KindFile}

// Reason is the class of a blocked report; fanind decides what follows from it.
type Reason string

// The blocked reasons; model.AllBlockedReasons holds the same list.
const (
	ReasonVerifyRedOutsideDiff Reason = "verify_red_outside_diff"
	ReasonNeedsSecret          Reason = "needs_secret"
	ReasonNeedsDecision        Reason = "needs_decision"
	ReasonEnvBroken            Reason = "env_broken"
)

// Reasons lists every Reason.
var Reasons = []Reason{ReasonVerifyRedOutsideDiff, ReasonNeedsSecret, ReasonNeedsDecision, ReasonEnvBroken}

// TextCap is how many characters of Branch and Text the daemon keeps, joined into one line (see SCENARIOS AW-2).
const TextCap = 400

// Environment the daemon sets for a worker's MCP server.
const (
	EnvURL      = "FANIN_URL"
	EnvRunID    = "FANIN_RUN_ID"
	EnvRunToken = "FANIN_RUN_TOKEN"
	// EnvRolloverPct is the project's rollover share; a main-thread call at that share of the window is late.
	EnvRolloverPct = "FANIN_ROLLOVER_PCT"
)

// ResultFileName is the fallback report in the run directory, for workers without MCP.
const ResultFileName = "result.json"

// ErrUnreadable is a result.json that is not one JSON object of the ResultFile shape.
var ErrUnreadable = errors.New("faninmcp: unreadable result file")

// Report is a worker's result; each kind needs its one field (see the Kind constants and NewServer).
type Report struct {
	Kind        Kind         `json:"kind" jsonschema:"the outcome: done_pr, pushed, committed, issue, nothing, blocked or file"`
	PR          int          `json:"pr,omitempty" jsonschema:"pull request number; required for done_pr"`
	Branch      string       `json:"branch,omitempty" jsonschema:"branch name; required for pushed and committed"`
	Issue       int          `json:"issue,omitempty" jsonschema:"issue number; required for issue"`
	IssueURL    string       `json:"issue_url,omitempty" jsonschema:"web address of the issue, absolute http(s)"`
	Text        string       `json:"text,omitempty" jsonschema:"reason for nothing, the question or cause for blocked, or a note; one line, at most 400 characters are kept"`
	Reason      Reason       `json:"reason,omitempty" jsonschema:"required for blocked: verify_red_outside_diff, needs_secret, needs_decision or env_broken"`
	Test        string       `json:"test,omitempty" jsonschema:"repo path of the red test, with an optional :line; required for verify_red_outside_diff"`
	WidenPaths  []string     `json:"widen_paths,omitempty" jsonschema:"blocked only: the exact files outside allowed_paths the push guard refused; fanind adds them itself where its rule allows"`
	File        string       `json:"file,omitempty" jsonschema:"path of the result file, .html (self-contained) or .md; required for file, an analysis's only result"`
	Content     string       `json:"content,omitempty" jsonschema:"the body of the result file; the MCP tool fills it from file, result.json carries it inline"`
	Attachments []Attachment `json:"attachments,omitempty" jsonschema:"done_pr, pushed and committed only: up to 10 html or image files (a mockup) fanind shows read-only under the task"`
}

// Attachment is a file of a PR report: an html page or an image, at most 2 MiB.
type Attachment struct {
	File    string `json:"file" jsonschema:"path of the file, .html (self-contained), .png, .jpg, .gif or .webp"`
	Content []byte `json:"content,omitempty" jsonschema:"the bytes of the file; the MCP tool fills it from file, result.json carries it inline"`
}

// Progress is a worker's heartbeat with an optional note.
type Progress struct {
	Text string `json:"text,omitempty" jsonschema:"what the worker is doing now; one line, at most 400 characters are kept"`
}

// ResultFile is the content of result.json: the report plus the run token, since no request carries it.
type ResultFile struct {
	Token string `json:"token" jsonschema:"the run token from $FANIN_RUN_TOKEN"`
	Report
}

// ParseResultFile reads one result.json; anything but one known-field object with token and kind is ErrUnreadable.
func ParseResultFile(data []byte) (ResultFile, error) {
	var f ResultFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return ResultFile{}, fmt.Errorf("%w: %w; write one JSON object with token, kind and the kind's field",
			ErrUnreadable, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ResultFile{}, fmt.Errorf("%w: data after the JSON object; write exactly one object", ErrUnreadable)
	}
	if f.Token == "" {
		return ResultFile{}, fmt.Errorf("%w: no token; copy $%s into the token field", ErrUnreadable, EnvRunToken)
	}
	if f.Kind == "" {
		return ResultFile{}, fmt.Errorf("%w: no kind; set kind to one of %v", ErrUnreadable, Kinds)
	}
	return f, nil
}
