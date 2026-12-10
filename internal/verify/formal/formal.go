// Package formal reads the coverage records of the formal-verification skills and decides which areas a diff
// touches and whether a record is stale (docs/dev/spec/formal.md, SCENARIOS FV-3, FV-6).
package formal

import (
	"context"
	"errors"
	"io/fs"

	"github.com/polandy/fanin/internal/runtime"
)

// Sentinels of Load and Staleness, matched with errors.Is.
var (
	// ErrUnreadable is a skills directory or coverage file that cannot be read.
	ErrUnreadable = errors.New("formal: unreadable")
	// ErrInvalid is a coverage file with bad frontmatter.
	ErrInvalid = errors.New("formal: invalid coverage file")
	// ErrGit is a git answer that cannot be read.
	ErrGit = errors.New("formal: git unreadable")
)

// Record is one property of an area's coverage.md.
type Record struct {
	Area, File, Property, Statement, Harm, Tool, ToolVersion, Command, Bounds, Assumptions string
	Files, Functions                                                                       []string
	SyncCommit                                                                             string
	// Repo is the working directory of the git calls; empty means the runner's own.
	Repo string
}

// Verdict is the staleness of one record.
type Verdict struct {
	Stale  bool
	Reason string
	Files  []string
}

// Load parses every coverage.md of the formal-verify skills under fsys.
func Load(fsys fs.FS) ([]Record, error) { return nil, nil }

// Select returns the records whose files match a changed file.
func Select(records []Record, changed []string) []Record { return nil }

// Staleness reports whether covered files changed between the record's sync commit and head.
func Staleness(ctx context.Context, r runtime.Runner, rec Record, head string) (Verdict, error) {
	return Verdict{}, nil
}
