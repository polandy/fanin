package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// nudgesOf counts the nudges called name the task got over all its runs.
func (s *Scheduler) nudgesOf(ctx context.Context, id model.TaskID, name prompt.Name) (int, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventWorkerNudged && ev.Detail == string(name) {
			n++
		}
	}
	return n, nil
}

// headReader answers the gate's first PR read with the head the scheduler already read.
type headReader struct {
	gate.Reader
	head *forge.PR
}

func (h *headReader) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	if h.head != nil {
		pr := *h.head
		h.head = nil
		return pr, nil
	}
	return h.Reader.PR(ctx, repo, n)
}

// Patches forwards the diff read to the wrapped reader, so the guard still sees a forge that offers diffs.
func (h *headReader) Patches(ctx context.Context, repo string, n int) ([]forge.FilePatch, error) {
	p, ok := h.Reader.(forge.Patches)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot read PR diffs", gate.ErrUnreadable, repo)
	}
	return p.Patches(ctx, repo, n)
}

// issueRef is the issue a result filed, by URL or number.
func issueRef(res model.Result) string {
	if res.IssueURL != "" {
		return res.IssueURL
	}
	return "#" + strconv.Itoa(res.Issue)
}
