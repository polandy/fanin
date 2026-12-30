package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/polandy/fanin/internal/atomicfile"
)

// The modes of the kept review texts and their directories.
const (
	textPerm    = 0o600
	textDirPerm = 0o700
)

// TextUnreadable is logged when the kept text of the earlier review cannot be read; the review is then a full one.
const TextUnreadable = "review: the kept text of the earlier review is unreadable, reviewing the whole PR"

// Texts is the directory that keeps the comment text of the newest review of each PR as its run gave it, so nobody
// reads a review back from the PR's comments (SCENARIOS OC-83). An empty one keeps nothing.
type Texts string

// kept is the newest review of a PR: the head it reviewed and its comment, without the marker.
type kept struct {
	Head string `json:"head"`
	Body string `json:"body"`
	// Held is set when the review did not finish and only its not ready stands (SCENARIOS OC-85).
	Held bool `json:"held,omitempty"`
}

// WithTexts keeps the text of each review in t and takes the earlier review of an incremental one from it.
func WithTexts(t Texts) Option { return func(r *Reviewer) { r.texts = t } }

func (t Texts) path(project string, number int) string {
	return filepath.Join(string(t), project, strconv.Itoa(number)+".json")
}

// keep replaces the review kept for PR number of project by k.
func (t Texts) keep(project string, number int, k kept) error {
	if t == "" {
		return nil
	}
	return write(t.path(project, number), k, project, number)
}

// write replaces the file at path, which belongs to PR number of project, by v as JSON.
func write(path string, v any, project string, number int) error {
	data, err := json.Marshal(v)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), textDirPerm)
	}
	if err == nil {
		err = atomicfile.Write(path, data, textPerm)
	}
	if err != nil {
		return fmt.Errorf("review: keep the review state of PR #%d of project %s in %s; make it writable: %w", number,
			project, path, err)
	}
	return nil
}

// read returns the review kept for PR number of project; none matches os.ErrNotExist.
func (t Texts) read(project string, number int) (kept, error) {
	if t == "" {
		return kept{}, fmt.Errorf("review: no directory keeps the review texts: %w", os.ErrNotExist)
	}
	path := t.path(project, number)
	data, err := os.ReadFile(path)
	if err != nil {
		return kept{}, fmt.Errorf("review: read the review text of PR #%d of project %s: %w", number, project, err)
	}
	var k kept
	if err := json.Unmarshal(data, &k); err != nil {
		return kept{}, fmt.Errorf("%w: review text %s; the next review of the PR replaces it: %w", ErrUnreadable, path, err)
	}
	return k, nil
}

// Latest returns the canonical text of the newest review of PR number of project, whole: the Blockers section leads,
// then the Findings, then the rest and the verdict line.
func (t Texts) Latest(project string, number int) (string, error) {
	k, err := t.read(project, number)
	if err != nil {
		return "", err
	}
	_, text, err := Parse(k.Body)
	if err != nil {
		return "", fmt.Errorf("review text of PR #%d of project %s: %w", number, project, err)
	}
	return blockersFirst(text), nil
}

// unfinished reports whether no finished review of req.Since is kept: the newest did not finish, is of a head other
// than Since, or cannot be read. The next review then builds on none (OC-85). Only a review of the new part builds on
// the newest review up to Since that ran: a whole review after a skip or a carry builds on none.
func (t Texts) unfinished(req Request, newPart bool) bool {
	k, err := t.read(req.Project, req.Number)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return k.Held || req.Since != "" && k.Head != req.Since && (!newPart || k.Head != ranHead(req.History, req.Since))
}

// notReady returns the kept review of the request's PR when it finished, reviewed head since and was not ready.
func (t Texts) notReady(ctx context.Context, req Request, since string) (string, bool) {
	return t.finished(ctx, req, since, NotReady)
}

// ready returns the kept review of the request's PR when it finished, reviewed head since and was ready (OC-86).
func (t Texts) ready(ctx context.Context, req Request, since string) (string, bool) {
	return t.finished(ctx, req, since, Ready)
}

// finished returns the kept review of the request's PR when it finished, reviewed head since and has verdict want.
func (t Texts) finished(ctx context.Context, req Request, since string, want Verdict) (string, bool) {
	k, err := t.read(req.Project, req.Number)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.WarnContext(ctx, TextUnreadable, "project", req.Project, "task_id", req.TaskID, "run_id", req.RunID,
				"pr", req.Number, "err", err)
		}
		return "", false
	}
	v, _, err := Parse(k.Body)
	return k.Body, err == nil && v == want && k.Head == since && !k.Held
}
