package review

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// reasonPureMove is the one reason a Test-First trailer may give, which fanind proves from the PR diff (OC-74).
const reasonPureMove = "pure move"

const (
	trailerKey  = "Test-First:"
	trailerNone = "none"
	devNull     = "/dev/null"
)

// metaHeaders mark a file change that is no change of lines.
var metaHeaders = []string{"old mode ", "new mode ", "copy from ", "copy to ", "Binary files ", "GIT binary patch"}

// noReplaceObjects keeps a local replace ref from changing a blob, tree or commit the proof reads.
const noReplaceObjects = "--no-replace-objects"

// diffFlags pin every diff.* key of the git config the proof's diff would read: no filter, prefix, algorithm or
// context of the config changes what parseDiff reads.
var diffFlags = []string{noReplaceObjects, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative",
	"--submodule=short", "--diff-algorithm=myers", "--src-prefix=a/", "--dst-prefix=b/", "--find-renames", "--unified=0",
	"--inter-hunk-context=0"}

// trailer is the Test-First line of a commit message.
type trailer struct {
	sha, reason string
	// formed is false when the line is no `none (<reason>)`; reason then holds all of it.
	formed bool
}

// exemption reads the Test-First trailers of the PR's own commits and proves the first accepted reason from the diff
// against the merge base: the verdict and the note for the reason, orderBroken without a note when no commit has one.
func (r *Reviewer) exemption(ctx context.Context, dir, base, head string) (verdict, note string, err error) {
	trailers, err := r.trailers(ctx, dir, base, head)
	if err != nil {
		return "", "", err
	}
	if len(trailers) == 0 {
		return orderBroken, "", nil
	}
	i := slices.IndexFunc(trailers, trailer.pureMove)
	if i < 0 {
		return orderBroken, refused(trailers[0]), nil
	}
	t := trailers[i]
	mb, err := r.gitOut(ctx, dir, noReplaceObjects, "merge-base", remote+"/"+base, head)
	if mb = strings.TrimSpace(mb); err == nil && mb == "" {
		err = fmt.Errorf("%w: git merge-base answered no commit", ErrUnreadable)
	}
	if err != nil {
		return "", "", fmt.Errorf("review: the merge base of %s and %s/%s: %w", short(head), remote, base, err)
	}
	files, err := r.changes(ctx, dir, mb, head)
	if err != nil {
		return "", "", err
	}
	failed, err := r.provePureMove(ctx, dir, mb, head, files)
	if err != nil {
		return "", "", err
	}
	if failed != "" {
		return orderBroken, unproved(t, failed), nil
	}
	return orderExempt, fmt.Sprintf("exempt by the %s %s (%s) trailer of %s, proved from the diff against the merge "+
		"base %s", trailerKey, trailerNone, t.reason, short(t.sha), short(mb)), nil
}

// trailers reads the Test-First trailers of the first-parent non-merge commits of head above the base, oldest first.
func (r *Reviewer) trailers(ctx context.Context, dir, base, head string) ([]trailer, error) {
	out, err := r.gitOut(ctx, dir, noReplaceObjects, "log", "-z", "--reverse", "--first-parent",
		"--no-merges", "--format=%H%n%B", remote+"/"+base+".."+head)
	if err != nil {
		return nil, fmt.Errorf("review: the commit messages of %s for the Test-First trailer: %w", short(head), err)
	}
	return parseTrailers(out), nil
}

// changes reads the diff between two revisions for provePureMove.
func (r *Reviewer) changes(ctx context.Context, dir, from, to string) ([]fileChange, error) {
	diff, err := r.gitOut(ctx, dir, append(slices.Clone(diffFlags), from, to)...)
	if err != nil {
		return nil, fmt.Errorf("review: the diff of %s against %s for the pure move: %w", short(to), short(from), err)
	}
	return parseDiff(diff), nil
}

// withoutProved drops from a broken order each first source commit that carries a pure move trailer of its own and
// that provePureMove proves from the commit's diff against its parent (SCENARIOS GD-16). It stops at the first commit
// it cannot drop; the note says why that commit's trailer does not count, empty without one.
func (r *Reviewer) withoutProved(ctx context.Context, dir, base, head string, commits []commit) (kept []commit,
	note string, err error) {
	trailers, err := r.trailers(ctx, dir, base, head)
	if err != nil {
		return nil, "", err
	}
	kept = slices.Clone(commits)
	for {
		if verdict, _ := orderVerdict(kept); verdict != orderBroken {
			return kept, "", nil
		}
		i := firstOf(kept, kindSource)
		note, proved, err := r.proveCommit(ctx, dir, kept[i], trailers)
		if err != nil {
			return nil, "", err
		}
		if !proved {
			return kept, note, nil
		}
		kept = slices.Delete(kept, i, i+1)
	}
}

// proveCommit reports whether c is a proved pure move by its own trailer, and why its trailer does not count.
func (r *Reviewer) proveCommit(ctx context.Context, dir string, c commit, trailers []trailer) (note string, proved bool,
	err error) {
	own := slices.DeleteFunc(slices.Clone(trailers), func(t trailer) bool { return t.sha != c.sha })
	if len(own) == 0 {
		return "", false, nil
	}
	i := slices.IndexFunc(own, trailer.pureMove)
	if i < 0 {
		return refused(own[0]), false, nil
	}
	parent := c.sha + "^"
	files, err := r.changes(ctx, dir, parent, c.sha)
	if err != nil {
		return "", false, err
	}
	failed, err := r.provePureMove(ctx, dir, parent, c.sha, files)
	if err != nil {
		return "", false, err
	}
	if failed == "" {
		failed = missingSource(c, files)
	}
	if failed != "" {
		return unproved(own[i], failed), false, nil
	}
	return "", true, nil
}

// missingSource names a source file of c the diff does not hold: a diff that misses one proves nothing about it.
func missingSource(c commit, files []fileChange) string {
	for _, f := range c.files {
		if kindOf(f) == kindSource && !slices.ContainsFunc(files, func(d fileChange) bool {
			return slices.Contains(d.paths(), f)
		}) {
			return "its diff does not hold " + f
		}
	}
	return ""
}

// pureMove reports whether the trailer gives the one accepted reason.
func (t trailer) pureMove() bool { return t.formed && t.reason == reasonPureMove }

// unproved says why a pure move trailer is not proved.
func unproved(t trailer, failed string) string {
	return fmt.Sprintf("the trailer of %s says %s, but %s", short(t.sha), t.reason, failed)
}

// refused says why a trailer is not accepted.
func refused(t trailer) string {
	if !t.formed {
		return fmt.Sprintf("the trailer %q is not accepted; write %s %s (%s), or commit the failing test first",
			trailerKey+" "+t.reason, trailerKey, trailerNone, reasonPureMove)
	}
	return fmt.Sprintf("reason %q is not accepted; use %s, or commit the failing test first", t.reason, reasonPureMove)
}

// parseTrailers reads `git log -z --format=%H%n%B` output (a message holds no NUL):
// every Test-First line, oldest commit first.
func parseTrailers(out string) []trailer {
	var ts []trailer
	for _, chunk := range strings.Split(out, "\x00") {
		sha, body, _ := strings.Cut(chunk, "\n")
		for _, l := range strings.Split(body, "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimRight(l, " \t\r"), trailerKey); ok {
				reason, formed := trailerReason(rest)
				ts = append(ts, trailer{sha: strings.TrimSpace(sha), reason: reason, formed: formed})
			}
		}
	}
	return ts
}

// trailerReason is the text in the parentheses of `none (<reason>)` and true, or the whole text and false.
func trailerReason(rest string) (string, bool) {
	rest = strings.TrimSpace(rest)
	inner, ok := strings.CutPrefix(rest, trailerNone+" (")
	if !ok || !strings.HasSuffix(inner, ")") {
		return rest, false
	}
	return strings.TrimSpace(strings.TrimSuffix(inner, ")")), true
}

// diffLine is a changed line and its number in its side of the diff.
type diffLine struct {
	num  int
	text string
}

// fileChange is one file of a -U0 diff.
type fileChange struct {
	oldPath, newPath string
	// meta is a change git shows as no line: a mode, a copy or a binary file; quoted is a path git quotes.
	meta, quoted bool
	// stray is a line of a hunk that is no change: a -U0 diff has none.
	stray          bool
	removed, added []diffLine
}

// paths are the file's old and new path; a path git quotes is left out.
func (f fileChange) paths() []string {
	return slices.Compact(slices.DeleteFunc([]string{f.oldPath, f.newPath}, func(p string) bool { return p == "" }))
}

// kind is test when a path is test code, else source when one is or git quotes it.
func (f fileChange) kind() fileKind {
	ps := f.paths()
	kinds := make([]fileKind, len(ps))
	for i, p := range ps {
		kinds[i] = kindOf(p)
	}
	switch {
	case slices.Contains(kinds, kindTest):
		return kindTest
	case len(ps) == 0, slices.Contains(kinds, kindSource):
		return kindSource
	}
	return kindOther
}

// parseDiff reads `git diff --find-renames --unified=0` output.
func parseDiff(diff string) []fileChange {
	var files []fileChange
	var oldN, newN int
	inHunk := false
	lines := strings.Split(diff, "\n")
	last := len(lines) - 1
	for i, l := range lines {
		if strings.HasPrefix(l, diffStart) {
			rest := strings.TrimPrefix(l, diffStart)
			p := headerPath(rest)
			files = append(files, fileChange{oldPath: p, newPath: p, quoted: strings.Contains(rest, `"`)})
			inHunk = false
			continue
		}
		if len(files) == 0 {
			continue
		}
		f := &files[len(files)-1]
		switch {
		case strings.HasPrefix(l, hunkStart):
			inHunk = true
			oldN, newN = hunkStarts(l)
		case inHunk && strings.HasPrefix(l, "-"):
			f.removed = append(f.removed, diffLine{oldN, l[1:]})
			oldN++
		case inHunk && strings.HasPrefix(l, "+"):
			f.added = append(f.added, diffLine{newN, l[1:]})
			newN++
		case inHunk && strings.HasPrefix(l, `\`):
		case inHunk && (l != "" || i < last):
			f.stray = true
		case inHunk:
		case strings.HasPrefix(l, "--- "):
			f.oldPath = sidePath(strings.TrimPrefix(l, "--- "), "a/")
			f.quoted = f.quoted || strings.HasPrefix(l, `--- "`)
		case strings.HasPrefix(l, "+++ "):
			f.newPath = sidePath(strings.TrimPrefix(l, "+++ "), "b/")
			f.quoted = f.quoted || strings.HasPrefix(l, `+++ "`)
		case strings.HasPrefix(l, "new file mode "):
			f.oldPath, f.meta = "", f.meta || !plainMode(l)
		case strings.HasPrefix(l, "deleted file mode "):
			f.newPath, f.meta = "", f.meta || !plainMode(l)
		case strings.HasPrefix(l, "rename from "), strings.HasPrefix(l, "rename to "):
			f.rename(l)
		case slices.ContainsFunc(metaHeaders, func(h string) bool { return strings.HasPrefix(l, h) }):
			f.meta = true
		}
	}
	return files
}

// rename reads a `rename from <path>` or `rename to <path>` line.
func (f *fileChange) rename(l string) {
	name, p, _ := strings.Cut(strings.TrimPrefix(l, "rename "), " ")
	f.quoted = f.quoted || strings.HasPrefix(p, `"`)
	if name == "from" {
		f.oldPath = p
	} else {
		f.newPath = p
	}
}

// plainMode reports whether a `new file mode` or `deleted file mode` line names a regular file.
func plainMode(l string) bool {
	return strings.HasSuffix(l, " 100644") || strings.HasSuffix(l, " 100755")
}

// headerPath is the path of `a/<p> b/<p>`, empty when the two differ or git quotes them.
func headerPath(s string) string {
	if len(s)%2 == 0 || !strings.HasPrefix(s, "a/") {
		return ""
	}
	a, b := s[:len(s)/2], s[len(s)/2+1:]
	if !strings.HasPrefix(b, "b/") || a[2:] != b[2:] {
		return ""
	}
	return a[2:]
}

// sidePath is the path of a ---/+++ line; /dev/null keeps the header's path.
func sidePath(s, prefix string) string {
	s = strings.TrimSuffix(s, "\t") // git closes a path with a space with a tab
	if s == devNull {
		return ""
	}
	p, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return ""
	}
	return p
}

// hunkStarts reads the first old and new line numbers of `@@ -a[,b] +c[,d] @@`.
func hunkStarts(l string) (oldStart, newStart int) {
	fs := strings.Fields(l)
	if len(fs) < 3 {
		return 0, 0
	}
	num := func(s string) int {
		n, err := strconv.Atoi(strings.SplitN(s[1:], ",", 2)[0])
		if err != nil {
			return 0 // no line 0, so a malformed number drops no line
		}
		return n
	}
	return num(fs[1]), num(fs[2])
}
