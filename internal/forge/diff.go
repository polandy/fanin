package forge

import (
	"context"
	"fmt"
	"strings"
)

// FilePatch is the hunk text of one file a pull request changes; Patch is empty for a file git gives no hunks for,
// such as a binary one.
type FilePatch struct {
	Path  string
	Patch string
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

const (
	diffHeader  = "diff --git "
	hunkMark    = "@@"
	newFilePre  = "+++ b/"
	oldFilePre  = "--- a/"
	devNull     = "/dev/null"
	renameToPre = "rename to "
	bSide       = " b/"
)

// SplitDiff splits the output of a full git diff into one FilePatch per file. Text without a diff header is an
// error wrapping ErrUnreadable, never an empty list.
func SplitDiff(diff string) ([]FilePatch, error) {
	var out []FilePatch
	inHunks := false
	var cur *FilePatch
	var body strings.Builder
	var deleted bool
	flush := func() {
		if cur != nil {
			cur.Patch = body.String()
			out = append(out, *cur)
		}
		body.Reset()
		inHunks, deleted = false, false
	}
	for line := range strings.Lines(diff) {
		text := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(text, diffHeader):
			flush()
			cur = &FilePatch{}
			if i := strings.LastIndex(text, bSide); i >= 0 {
				cur.Path = text[i+len(bSide):]
			}
		case cur == nil:
			continue
		case inHunks:
			body.WriteString(line)
		case strings.HasPrefix(text, hunkMark):
			inHunks = true
			body.WriteString(line)
		case strings.HasPrefix(text, renameToPre):
			cur.Path = strings.TrimPrefix(text, renameToPre)
		case text == "+++ "+devNull:
			deleted = true
		case strings.HasPrefix(text, newFilePre):
			cur.Path = strings.TrimPrefix(text, newFilePre)
		case strings.HasPrefix(text, oldFilePre) && deleted:
			cur.Path = strings.TrimPrefix(text, oldFilePre)
		}
	}
	flush()
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: diff has no %q header; got %q", ErrUnreadable, diffHeader, head(diff))
	}
	for _, p := range out {
		if p.Path == "" {
			return nil, fmt.Errorf("%w: diff file without a path", ErrUnreadable)
		}
	}
	return out, nil
}

func head(s string) string { return s[:min(len(s), 80)] }
