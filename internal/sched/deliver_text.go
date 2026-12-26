package sched

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// pushedLine matches the line PushPRBody writes, for any task and run.
var pushedLine = regexp.MustCompile(`^Pushed by fanind through ` + PushToolName + ` for task \S+, run \S+\.$`)

// setPRText sets body, and title unless it is empty, on pr and keeps fanind's own lines of the live body (RH-43, RH-44).
func setPRText(ctx context.Context, f PushForge, pr OCPR, title, body string) error {
	live, err := f.PR(ctx, pr.Repo, pr.Number)
	if err == nil {
		err = f.SetText(ctx, pr.Repo, pr.Number, title, keepOwnLines(live.Body, body))
	}
	if err != nil {
		return fmt.Errorf("sched: set the text of PR #%d of %s: %w; the branch is pushed, call %s again", pr.Number,
			pr.Repo, err, PushToolName)
	}
	return nil
}

// keepOwnLines leads body with the lines fanind wrote into live that body lacks; the end of a body is its trailers.
func keepOwnLines(live, body string) string {
	has := func(line string) bool {
		return slices.ContainsFunc(strings.Split(body, "\n"), func(l string) bool { return strings.TrimSpace(l) == line })
	}
	var kept []string
	for line := range strings.SplitSeq(live, "\n") {
		line = strings.TrimSpace(line)
		if ownLine(line) && !has(line) && !slices.Contains(kept, line) {
			kept = append(kept, line)
		}
	}
	if len(kept) == 0 {
		return body
	}
	return strings.Join(kept, "\n") + "\n\n" + body
}

// ownLine reports whether fanind wrote line into a PR body it opened.
func ownLine(line string) bool {
	return line == forge.Footer || strings.HasPrefix(line, OCBuiltBy) || pushedLine.MatchString(line)
}
