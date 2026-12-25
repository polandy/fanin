package review

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
)

// commentMarkers opens a whole-line comment, by file extension; any other extension has none.
var commentMarkers = map[string]string{
	goExt: "//", ".ts": "//", ".tsx": "//", ".js": "//", ".jsx": "//", ".mjs": "//", ".cjs": "//",
	".sh": "#", ".py": "#", ".yaml": "#", ".yml": "#", ".toml": "#",
}

// directives start a comment text that a tool reads, which is code.
var directives = []string{"go:", "+build", "nolint", "eslint", "@ts-", "prettier-", "shellcheck", "noqa", "type:", "!",
	"fanin", "exempt", "istanbul", "v8", "c8", "biome"}

// headersOfSource mark a diff that changes more than lines: the file stays source.
var headersOfSource = []string{"new file mode ", "deleted file mode ", "old mode ", "new mode ", "rename ", "copy ",
	"Binary files ", "GIT binary patch"}

const (
	diffStart = "diff --git "
	hunkStart = "@@"
)

// commentVerdict marks the files a commit changes in comments only (SCENARIOS OC-71), up to the first real source
// change of a broken order, which decides it.
func (r *Reviewer) commentVerdict(ctx context.Context, dir string, commits []commit) ([]commit, error) {
	if v, _ := orderVerdict(commits); v != orderBroken {
		return commits, nil
	}
	out := slices.Clone(commits)
	for i, c := range out {
		for _, f := range c.files {
			if kindOf(f) != kindSource || c.helpers[f] {
				continue
			}
			only, err := r.commentOnly(ctx, dir, c.sha, f)
			if err != nil {
				return nil, fmt.Errorf("review: the diff of %s at %s: %w", f, short(c.sha), err)
			}
			if !only {
				return out, nil
			}
			if out[i].comments == nil {
				out[i].comments = map[string]bool{}
			}
			out[i].comments[f] = true
		}
	}
	return out, nil
}

// commentOnly reports whether sha changes only blank and whole-line comment lines of file.
func (r *Reviewer) commentOnly(ctx context.Context, dir, sha, file string) (bool, error) {
	marker, ok := commentMarkers[path.Ext(file)]
	if !ok {
		return false, nil
	}
	out, err := r.gitOut(ctx, dir, "show", "--first-parent", "--format=", "--unified=0", "--no-color",
		"--no-ext-diff", "--no-textconv", sha, "--", ":(literal)"+file)
	if err != nil {
		return false, err
	}
	return onlyComments(out, marker), nil
}

// onlyComments reports whether diff has changed lines and every one is blank or a whole-line comment.
func onlyComments(diff, marker string) bool {
	inHunk, changed := false, false
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, diffStart):
			inHunk = false
		case strings.HasPrefix(l, hunkStart):
			inHunk = true
		case !inHunk:
			if slices.ContainsFunc(headersOfSource, func(h string) bool { return strings.HasPrefix(l, h) }) {
				return false
			}
		case strings.HasPrefix(l, "+"), strings.HasPrefix(l, "-"):
			if !commentLine(l[1:], marker) {
				return false
			}
			changed = true
		}
	}
	return changed
}

func commentLine(line, marker string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}
	text, ok := strings.CutPrefix(line, marker)
	if !ok {
		return false
	}
	text = strings.ToLower(strings.TrimSpace(text))
	return !slices.ContainsFunc(directives, func(d string) bool { return strings.HasPrefix(text, d) })
}
