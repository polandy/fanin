package forge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// FilePatch is the hunk text of one file a pull request changes; Patch is empty for a file git gives no hunks for,
// such as a binary one.
type FilePatch struct {
	Path  string
	Patch string
	// Irregular is set when the file is or was no regular file, such as a symlink or a submodule.
	Irregular bool
	// ModeUnknown is set when the diff shows no file mode, as for a pure rename: the file may be a symlink.
	ModeUnknown bool
	// Added is set for a file the diff creates.
	Added bool
	// From is the old path of a file git detected as renamed, "" for any other file.
	From string
	// Deleted is set for a file the diff removes.
	Deleted bool
}

// Patches is what a forge offers to read the diff of a pull request per file.
type Patches interface {
	// Patches lists the hunks of every file the pull request changes.
	Patches(ctx context.Context, repo string, number int) ([]FilePatch, error)
}

// AddedFiles is what a forge offers to list the paths a pull request adds, without those it modifies or removes.
type AddedFiles interface {
	// AddedFiles lists the paths the pull request adds.
	AddedFiles(ctx context.Context, repo string, number int) ([]string, error)
}

// StatusAdded is the forge's file status of a path a diff adds.
const StatusAdded = "added"

// StatusCopied is the forge's file status of a path a diff copies from another file; the path is new.
const StatusCopied = "copied"

// BaseDiff is what a base branch has beyond its merge base with a PR head.
type BaseDiff struct {
	// Commits counts the base commits the head lacks; 0 means the head contains the base.
	Commits int
	// Added lists the paths those commits add.
	Added []string
}

// BaseSync is what a forge offers to compare a PR head with its base branch and to bring the branch up to date
// (SCENARIOS MG-29, MG-30).
type BaseSync interface {
	// BaseAhead reads what base has beyond its merge base with head.
	BaseAhead(ctx context.Context, repo, base, head string) (BaseDiff, error)
	// UpdateBranch merges the base into the branch of PR number on the forge, bound to head where the forge can. merge
	// is the merge commit on top of head, "" when the forge does not name it (SCENARIOS MG-43).
	UpdateBranch(ctx context.Context, repo string, number int, head string) (merge string, err error)
}

// MergeBases is what a forge offers to name the commit a pull request branched from (SCENARIOS QL-6).
type MergeBases interface {
	// MergeBase returns the merge base of PR number's base branch and head; ErrHeadMoved when the PR is no longer at
	// head.
	MergeBase(ctx context.Context, repo string, number int, head string) (string, error)
}

const (
	diffHeader  = "diff --git "
	hunkMark    = "@@"
	newFileMark = "+++ "
	oldFileMark = "--- "
	oldSide     = "a/"
	newSide     = "b/"
	quoteMark   = `"`
	addedMark   = "+"
	removedMark = "-"
	devNull     = "/dev/null"
	renameToPre = "rename to "
	renameOfPre = "rename from "
	newFileMode = "new file mode "
	deletedMode = "deleted file mode "
	indexPre    = "index "
	// regularMode starts the git mode of every regular file, executable or not.
	regularMode = "100"
)

// modePres start the header lines of a diff that end in a file mode.
var modePres = []string{"new file mode ", "deleted file mode ", "old mode ", "new mode "}

// headerMode returns the file mode a diff header line names; ok is false for a line without one.
func headerMode(line string) (mode string, ok bool) {
	for _, pre := range modePres {
		if mode, ok = strings.CutPrefix(line, pre); ok {
			return mode, true
		}
	}
	if rest, isIndex := strings.CutPrefix(line, indexPre); isIndex {
		_, mode, ok = strings.Cut(rest, " ")
		return mode, ok
	}
	return "", false
}

// SplitDiff splits the output of a full git diff into one FilePatch per file. Text without a diff header is an
// error wrapping ErrUnreadable, never an empty list.
func SplitDiff(diff string) ([]FilePatch, error) {
	var out []FilePatch
	inHunks := false
	var cur *FilePatch
	var body strings.Builder
	var deleted, renamed bool
	var broken error
	flush := func() {
		if cur != nil {
			broken = errors.Join(broken, cur.readFrom(renamed))
			cur.Patch = body.String()
			cur.Deleted = cur.Deleted || deleted
			out = append(out, *cur)
		}
		body.Reset()
		inHunks, deleted, renamed = false, false, false
	}
	for line := range strings.Lines(diff) {
		text := strings.TrimRight(line, "\r\n")
		if cur != nil && !inHunks && cur.readMode(text) {
			continue
		}
		switch {
		case strings.HasPrefix(text, diffHeader):
			flush()
			cur = &FilePatch{ModeUnknown: true}
			broken = errors.Join(broken, cur.readHeader(text))
		case cur == nil:
			continue
		case inHunks:
			body.WriteString(line)
		case strings.HasPrefix(text, hunkMark):
			inHunks = true
			body.WriteString(line)
		case strings.HasPrefix(text, renameToPre):
			renamed = true
			broken = errors.Join(broken, cur.setPath(strings.TrimPrefix(text, renameToPre), ""))
		case strings.HasPrefix(text, renameOfPre):
			cur.From = strings.TrimPrefix(text, renameOfPre)
		case text == newFileMark+devNull:
			deleted = true
		case strings.HasPrefix(text, newFileMark):
			broken = errors.Join(broken, cur.setPath(fileMarkPath(text, newFileMark), newSide))
		case strings.HasPrefix(text, oldFileMark) && cur.Deleted:
			broken = errors.Join(broken, cur.setPath(fileMarkPath(text, oldFileMark), oldSide))
		}
	}
	flush()
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: diff has no %q header; got %q", ErrUnreadable, diffHeader, head(diff))
	}
	if broken != nil {
		return nil, broken
	}
	for _, p := range out {
		if p.Path == "" {
			return nil, fmt.Errorf("%w: diff file without a path", ErrUnreadable)
		}
	}
	return out, nil
}

// fileMarkPath is the path of a "---" or "+++" line; git ends a path that holds a space with a tab.
func fileMarkPath(text, mark string) string {
	return strings.TrimSuffix(strings.TrimPrefix(text, mark), "\t")
}

// readHeader takes the new path of a "diff --git" line into p.
func (p *FilePatch) readHeader(text string) error {
	side := " " + newSide
	if strings.HasSuffix(text, quoteMark) {
		side = " " + quoteMark + newSide
	}
	i := strings.LastIndex(text, side)
	if i < 0 {
		return nil
	}
	return p.setPath(text[i+1:], newSide)
}

// setPath sets p.Path to the path git wrote as raw below side; a raw outside side changes nothing.
func (p *FilePatch) setPath(raw, side string) error {
	plain, err := unquotePath(raw)
	if err != nil {
		return err
	}
	if path, ok := strings.CutPrefix(plain, side); ok {
		p.Path = path
	}
	return nil
}

// unquotePath is the path git wrote as raw; git quotes one that holds a quote, a control byte or bytes outside ASCII.
func unquotePath(raw string) (string, error) {
	if !strings.HasPrefix(raw, quoteMark) {
		return raw, nil
	}
	plain, err := strconv.Unquote(raw)
	if err != nil {
		return "", fmt.Errorf("%w: quoted diff path %s: %w", ErrUnreadable, raw, err)
	}
	return plain, nil
}

// readMode takes the file mode of a header line into p; it is false for a line without one.
func (p *FilePatch) readMode(text string) bool {
	mode, ok := headerMode(text)
	if !ok {
		return false
	}
	p.Added = p.Added || strings.HasPrefix(text, newFileMode)
	p.Deleted = p.Deleted || strings.HasPrefix(text, deletedMode)
	p.ModeUnknown = false
	p.Irregular = p.Irregular || !strings.HasPrefix(mode, regularMode)
	return true
}

// readFrom unquotes the old path of a renamed file, which git quotes when it holds bytes outside plain ASCII.
func (p *FilePatch) readFrom(renamed bool) error {
	if !renamed {
		return nil
	}
	if p.From == "" {
		return fmt.Errorf("%w: diff has %q without %q", ErrUnreadable, renameToPre, renameOfPre)
	}
	from, err := unquotePath(p.From)
	if err != nil {
		return err
	}
	p.From = from
	return nil
}

func head(s string) string { return s[:min(len(s), 80)] }

// ChangedLines counts the added and removed lines in the hunks of patches; the file headers are not counted.
func ChangedLines(patches []FilePatch) int64 {
	var n int64
	for _, p := range patches {
		inHunk := false
		for _, l := range strings.Split(p.Patch, "\n") {
			switch {
			case strings.HasPrefix(l, hunkMark):
				inHunk = true
			case inHunk && (strings.HasPrefix(l, addedMark) || strings.HasPrefix(l, removedMark)):
				n++
			}
		}
	}
	return n
}
