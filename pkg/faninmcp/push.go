package faninmcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// The errors of fanin_push (SCENARIOS RH-36, RH-37); fanind's push route maps them to 403 and 502.
var (
	// ErrPushRefused is a branch fanin_push will not push for the run: empty, not its own, the base, main, master or forge-protected.
	ErrPushRefused = errors.New("faninmcp: push refused")
	// ErrPushNotDelivered is a delivery that failed or answered no PR; it is never a success.
	ErrPushNotDelivered = errors.New("faninmcp: push not delivered")
)

// PushPath is the daemon route that delivers a run's branch and opens or reuses its PR (SCENARIOS RH-35 to RH-37).
func PushPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/push" }

// Push is the input of fanin_push and the body of its route: the run's own branch, and the PR text.
type Push struct {
	Branch string `json:"branch" jsonschema:"this run's own branch, as git branch --show-current names it"`
	Title  string `json:"title,omitempty" jsonschema:"the PR title; when this push opens the PR, empty takes the branch's last commit subject; for an open PR it is set only together with body"`
	Body   string `json:"body,omitempty" jsonschema:"the PR body; when this push opens the PR, empty takes the project's PR body; for an open PR it replaces the whole body, and empty leaves the PR text as it is"`
}

// PushAnswer is fanind's answer to a push: the pushed head, the PR and whether this push opened it or set its text.
type PushAnswer struct {
	Pushed string `json:"pushed"`
	PR     int    `json:"pr"`
	URL    string `json:"url"`
	Opened bool   `json:"opened"`
	// Updated is set when the push set the given text on a PR that was already open (SCENARIOS RH-43).
	Updated bool `json:"updated"`
	// Note names the changed files outside an advisory scope and those that need the owner's go (SCENARIOS SC-57, GD-17).
	Note string `json:"note,omitempty"`
	// Missing names the decisions the PR description misses, with the fix (SCENARIOS AW-73); the push went through.
	Missing string `json:"missing,omitempty"`
}

// Text renders the answer for the worker.
func (a PushAnswer) Text() string {
	how := "reused the open"
	switch {
	case a.Opened:
		how = "opened the"
	case a.Updated:
		how = "set the text of the open"
	}
	text := withNote(fmt.Sprintf("fanind pushed %s and %s PR #%d: %s; report done_pr with pr %d once, "+
		"later pushes need no report", a.Pushed, how, a.PR, a.URL, a.PR), a.Note)
	if a.Missing != "" {
		text = withNote(text, "the PR description misses decisions: "+a.Missing)
	}
	return text
}

// Push sends the run's branch to fanind, which pushes it and opens or reuses its PR; an answer without a PR is
// ErrAnswer, never a success.
func (c *Client) Push(ctx context.Context, in Push) (PushAnswer, error) {
	if strings.TrimSpace(in.Branch) == "" {
		return PushAnswer{}, fmt.Errorf("%w: branch is empty; name your branch (git branch --show-current)", ErrPushRefused)
	}
	var res PushAnswer
	if err := c.postThroughDrain(ctx, PushPath(c.run), in, &res); err != nil {
		return PushAnswer{}, err
	}
	if res.PR <= 0 || res.URL == "" {
		return PushAnswer{}, fmt.Errorf("%w: POST %s answered PR %d and URL %q; update fanin", ErrAnswer,
			PushPath(c.run), res.PR, res.URL)
	}
	return res, nil
}

// JoinNotes puts each note that is not empty on its own line.
func JoinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(n string) bool { return n == "" }), "\n")
}
