package intake

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

const (
	chainSeparator = "|"
	chainComment   = "#"
	// chainReplaces starts the optional last segment that names the failed or canceled task a line replaces.
	chainReplaces = "replaces="
	// chainAfter starts an optional last segment with an after entry; it takes the place of the wait on the line before.
	chainAfter = "after="
)

// ChainRequests reads a chain file (one "model|task" line per task, optionally ending in "|replaces=<id>" and
// "|after=<entry>" segments) into requests. Comment and blank lines are skipped but counted: a task's ID is "<project>-<file name>-<line>", so an edited file re-imports onto the same
// IDs. Each request without an after segment waits for the one before it (see SCENARIOS CH-1, CH-18, CH-100).
func ChainRequests(project, file string, r io.Reader) ([]TaskRequest, error) {
	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	var (
		out  []TaskRequest
		prev model.TaskID
	)
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, chainComment) {
			continue
		}
		mdl, text, ok := strings.Cut(line, chainSeparator)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, invalidf("%s line %d: %q is not 'model%stask'", file, n, line, chainSeparator)
		}
		text, replaces, entries, err := chainSegments(text)
		if err != nil {
			return nil, invalidf("%s line %d: %q: %v", file, n, line, err)
		}
		req := TaskRequest{
			ID: model.TaskID(fmt.Sprintf("%s-%s-%d", project, name, n)), Project: project,
			Task: strings.TrimSpace(text), Model: strings.TrimSpace(mdl), Replaces: replaces,
		}
		if len(entries) == 0 && prev != "" {
			entries = []string{string(prev)}
		}
		if req.After, req.AfterVerified, req.AfterStarted, err = model.SplitAfter(entries); err != nil {
			return nil, invalidf("%s line %d: %q: %v", file, n, line, err)
		}
		prev = req.ID
		out = append(out, req)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("intake: read chain file %s: %w", file, err)
	}
	return out, nil
}

// chainSegments cuts the replaces and after segments off the end of a chain line's text.
func chainSegments(line string) (text, replaces string, after []string, err error) {
	text = line
	for {
		i := strings.LastIndex(text, chainSeparator)
		if i < 0 {
			return text, replaces, after, nil
		}
		last := strings.TrimSpace(text[i+1:])
		if old, ok := strings.CutPrefix(last, chainReplaces); ok && replaces == "" {
			if replaces = strings.TrimSpace(old); replaces == "" {
				return "", "", nil, fmt.Errorf("an empty %s; name the task it replaces", chainReplaces)
			}
		} else if entry, ok := strings.CutPrefix(last, chainAfter); ok {
			if entry = strings.TrimSpace(entry); entry == "" {
				return "", "", nil, fmt.Errorf("an empty %s; name the task it waits for", chainAfter)
			}
			after = slices.Insert(after, 0, entry)
		} else {
			return text, replaces, after, nil
		}
		text = text[:i]
	}
}

// Enqueuer queues one request; ErrExists means it was queued before.
type Enqueuer interface {
	Enqueue(ctx context.Context, r TaskRequest) (model.Task, error)
}

// Linter is an Enqueuer that can dry-run a request.
type Linter interface {
	Enqueuer
	// Lint is the error Enqueue would answer for r; it queues nothing.
	Lint(ctx context.Context, r TaskRequest) error
}

// Lint dry-runs every request and returns those still to queue and the count already queued. It names every refused
// line in one error and stops at the first error that is no refusal (SCENARIOS IN-29).
func Lint(ctx context.Context, e Linter, reqs []TaskRequest) (pending []TaskRequest, skipped int, err error) {
	var refused []error
	unqueued := map[model.TaskID]bool{}
	for _, r := range reqs {
		probe := r
		// An earlier line that is not queued yet is no task the dry run could find.
		probe.After = slices.DeleteFunc(slices.Clone(r.After), func(id model.TaskID) bool { return unqueued[id] })
		switch err := e.Lint(ctx, probe); {
		case errors.Is(err, ErrExists):
			skipped++
			continue
		case errors.Is(err, ErrInvalid):
			refused = append(refused, fmt.Errorf("task %s: %w", r.ID, err))
		case err != nil:
			return nil, skipped, fmt.Errorf("lint task %s: %w", r.ID, err)
		}
		if err := namesPending(r, pending); err != nil {
			refused = append(refused, fmt.Errorf("task %s: %w", r.ID, err))
		}
		unqueued[r.ID] = true
		pending = append(pending, r)
	}
	return pending, skipped, errors.Join(refused...)
}

// namesPending refuses a text that needs an earlier, not yet queued line that r does not wait on; the dry run
// cannot see it, and Enqueue would refuse it after that line was queued (SCENARIOS IN-6).
func namesPending(r TaskRequest, pending []TaskRequest) error {
	tasks := make([]model.Task, len(pending))
	for i, p := range pending {
		tasks[i] = model.Task{ID: p.ID, Title: title(p.Task), State: model.TaskQueued}
	}
	for _, p := range model.NamedPredecessors(r.Task, tasks) {
		covered, started := r.covers(p.ID)
		if started {
			return invalidf("the text needs task %s (%s), and --after %s%s%s does not wait for its merge; use --after %s", p.ID,
				p.Title, p.ID, model.AfterLevelSep, model.AfterStarted, p.ID)
		}
		if !covered {
			return invalidf("the text needs task %s (%s), an earlier line it does not wait on; move it right after that line",
				p.ID, p.Title)
		}
	}
	return nil
}

// Import queues reqs in order and skips those already queued; it queues none when one fails the lint. An error
// after the lint stops it, and the next import skips what was queued.
func Import(ctx context.Context, e Linter, reqs []TaskRequest) (added, skipped int, err error) {
	pending, skipped, err := Lint(ctx, e, reqs)
	if err != nil {
		return 0, skipped, err
	}
	for _, r := range pending {
		switch _, err := e.Enqueue(ctx, r); {
		case err == nil:
			added++
		case errors.Is(err, ErrExists):
			skipped++
		default:
			return added, skipped, fmt.Errorf("import task %s: %w", r.ID, err)
		}
	}
	return added, skipped, nil
}
