package pick

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultTodoFile is the todo file of a project that names none, relative to its checkout.
const DefaultTodoFile = "TODO.md"

// ErrTodo is a todo file that does not parse; the model picker takes over (SCENARIOS PK-11).
var ErrTodo = errors.New("pick: todo file does not parse")

// idleReason is the reason of a pick that finds no open item left.
const idleReason = "no open todo item is left"

var (
	boxLine  = regexp.MustCompile(`^\s*[-*] \[.?\]`)
	itemLine = regexp.MustCompile(`^\s*[-*] \[( |x|X)\] (\S+)(?:\s+(\S.*?))?\s*$`)
)

// Item is one checklist line of the todo file: `- [ ] <ID> <title>`.
type Item struct {
	ID    string
	Title string
	Done  bool
}

// Task is the item as the worker's hint: its ID and title.
func (i Item) Task() string { return strings.TrimSpace(i.ID + " " + i.Title) }

// ParseTodo reads the checklist items of a todo file in file order; text between them is ignored. An empty file has
// no items; a file with text but no checklist line, or a checklist line without an ID, is ErrTodo.
func ParseTodo(text string) ([]Item, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var items []Item
	for n, line := range strings.Split(text, "\n") {
		if !boxLine.MatchString(line) {
			continue
		}
		m := itemLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%w: line %d %q is not `- [ ] <ID> <title>`; fix the line", ErrTodo, n+1, strings.TrimSpace(line))
		}
		items = append(items, Item{ID: m[2], Title: m[3], Done: m[1] != " "})
	}
	if items == nil {
		return nil, fmt.Errorf("%w: no `- [ ] <ID> <title>` line; write the open items as a checklist", ErrTodo)
	}
	return items, nil
}

// Taken is what the forge and git say is already under way for a project.
type Taken struct {
	// PRs are the head branches and titles of the open pull requests.
	PRs []string
	// Branches are the remote branch names.
	Branches []string
	// OwnerIssues are the titles of the open owner-decision issues.
	OwnerIssues []string
}

// Reads is the picker's view of the forge and git; a read it cannot answer is an error, never an empty Taken.
type Reads interface {
	Taken(ctx context.Context, req Request) (Taken, error)
}

// Fallback is the model picker the Chooser asks when the todo file does not parse.
type Fallback interface {
	Pick(ctx context.Context, req Request) (Result, error)
}

// Chooser picks the next todo item in Go and asks the model picker only for a todo file that does not parse.
type Chooser struct {
	reads    Reads
	fallback Fallback
	log      *slog.Logger
}

// NewChooser returns a Chooser over reads, with fallback as the model picker.
func NewChooser(reads Reads, fallback Fallback, log *slog.Logger) *Chooser {
	return &Chooser{reads: reads, fallback: fallback, log: log}
}

// Pick takes the first open item that no PR, branch, owner-decision issue or in-progress entry names (SCENARIOS
// PK-10). The model is left to the routing rules. No item left is idle (PK-3).
func (c *Chooser) Pick(ctx context.Context, req Request) (Result, error) {
	file := cmp.Or(req.TodoFile, DefaultTodoFile)
	raw, err := os.ReadFile(filepath.Join(req.Dir, file))
	var items []Item
	if err == nil {
		items, err = ParseTodo(string(raw))
	}
	if errors.Is(err, ErrTodo) || errors.Is(err, fs.ErrNotExist) {
		c.log.WarnContext(ctx, "pick: todo file unusable, the model picks", "project", req.Project, "file", file, "err", err)
		res, perr := c.fallback.Pick(ctx, req)
		res.Fallback = true
		return res, perr
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: read the todo file %s of %q: %w; make it readable", ErrBadPick, file, req.Project, err)
	}
	taken, err := c.reads.Taken(ctx, req)
	if err != nil {
		return Result{}, fmt.Errorf("%w: read what is in progress for %q: %w", ErrBadPick, req.Project, err)
	}
	for _, it := range items {
		if !it.Done && !taken.names(it.ID) && !mentions(req.InProgress, it.ID) {
			return Result{Task: it.Task()}, nil
		}
	}
	return Result{Idle: true, Reason: idleReason}, nil
}

func (t Taken) names(id string) bool {
	return mentions(t.PRs, id) || mentions(t.Branches, id) || mentions(t.OwnerIssues, id)
}

// mentions reports whether any text holds id as a whole token, ignoring case: AP-2 is in "feat/ap-2-x", not in "ap-20".
func mentions(texts []string, id string) bool {
	re := regexp.MustCompile(`(?i)(^|[^a-z0-9])` + regexp.QuoteMeta(id) + `([^a-z0-9]|$)`)
	for _, s := range texts {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}
