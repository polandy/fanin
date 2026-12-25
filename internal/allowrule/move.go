package allowrule

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/runtime"
)

// The commands and options of the move and delete forms (SCENARIOS PM-12, PM-13).
const (
	cmdRm  = "rm"
	cmdMv  = "mv"
	gitDir = ".git"
)

var (
	rmOptions = []string{"", "-f", "-r", "-rf"}
	mvOptions = []string{"", "-n", "-f"}
)

// pathWord is one literal path: no shell character, quote, glob, ~, backslash or leading dash.
var pathWord = regexp.MustCompile(`^[A-Za-z0-9._/+@,][A-Za-z0-9._/+@,=%:-]*$`)

// ErrResolve is a path resolution that gave no usable answer.
var ErrResolve = errors.New("allowrule: cannot resolve paths")

// Places are the directories a move or delete may touch: the task's worktree and the run's temp directory, either
// empty when the run has none, the hook's working directory for relative paths, and the guarded globs of the worktree.
type Places struct {
	Cwd      string
	Worktree string
	Scratch  string
	// Guarded are the guard and owner globs, relative to the worktree root.
	Guarded []string
}

// Resolve returns, for each path on the worker's host, the real path of the directory it names, "" when it names
// none; an error refuses.
type Resolve func(ctx context.Context, paths []string) ([]string, error)

// IsMove reports whether a Bash command starts with the rm or mv word, so a move form may apply.
func IsMove(input string) bool {
	word, _, _ := strings.Cut(input, " ")
	return word == cmdRm || word == cmdMv
}

// Moves reports whether a Bash command is one literal rm or mv form whose every path, its parent resolved, lies
// strictly inside the worktree or the temp directory, not at or below .git and clear of the guarded globs.
func Moves(ctx context.Context, tool, input string, pl Places, resolve Resolve) bool {
	if tool != bashTool || resolve == nil {
		return false
	}
	args, mv, ok := parseMove(input)
	if !ok {
		return false
	}
	tree := mv || strings.HasPrefix(input, cmdRm+" -r")
	ask := []string{pl.Worktree, pl.Scratch}
	paths := make([]string, len(args))
	for i, a := range args {
		p, ok := absPath(a, pl.Cwd)
		if !ok {
			return false
		}
		paths[i] = p
		ask = append(ask, filepath.Dir(p))
	}
	if mv {
		ask = append(ask, paths[1])
	}
	real, err := resolve(ctx, ask)
	if err != nil || len(real) != len(ask) {
		return false
	}
	wt, scratch := real[0], real[1]
	for i, p := range paths {
		parent := real[2+i]
		if parent == "" || !placed(filepath.Join(parent, filepath.Base(p)), wt, scratch, pl.Guarded, tree) {
			return false
		}
	}
	if target := real[len(real)-1]; mv && target != "" && !placed(target, wt, scratch, pl.Guarded, tree) {
		return false
	}
	return true
}

// parseMove splits a form into its paths; mv is true for the mv form.
func parseMove(input string) (paths []string, mv, ok bool) {
	words := strings.Split(input, " ")
	cmd, rest := words[0], words[1:]
	opt := ""
	if len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		opt, rest = rest[0], rest[1:]
	}
	switch {
	case cmd == cmdRm && slices.Contains(rmOptions, opt) && len(rest) > 0:
	case cmd == cmdMv && slices.Contains(mvOptions, opt) && len(rest) == 2:
		mv = true
	default:
		return nil, false, false
	}
	for _, w := range rest {
		if !pathWord.MatchString(w) || filepath.Clean(w) != w || w == "." ||
			slices.Contains(strings.Split(w, "/"), "..") {
			return nil, false, false
		}
	}
	return rest, mv, true
}

// absPath is word made absolute against cwd; a relative word needs a clean absolute cwd.
func absPath(word, cwd string) (string, bool) {
	if filepath.IsAbs(word) {
		return word, true
	}
	if cwd == "" || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return "", false
	}
	return filepath.Join(cwd, word), true
}

// placed reports whether p lies strictly inside wt or scratch, not at or below .git and, in wt, clear of guarded,
// with everything below p when tree.
func placed(p, wt, scratch string, guarded []string, tree bool) bool {
	for _, root := range []string{wt, scratch} {
		rel, ok := below(root, p)
		if !ok || slices.Contains(strings.Split(rel, "/"), gitDir) {
			continue
		}
		if root == wt && slices.ContainsFunc(guarded, func(g string) bool {
			return pathglob.Intersects(g, rel) || tree && pathglob.Intersects(g, rel+"/**")
		}) {
			return false
		}
		return true
	}
	return false
}

// below is p relative to root when p lies strictly inside it.
func below(root, p string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// LocalResolve resolves paths on fanind's own host.
func LocalResolve(_ context.Context, paths []string) ([]string, error) {
	out := make([]string, len(paths))
	for i, p := range paths {
		if p == "" {
			continue
		}
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrResolve, p, err)
		}
		if !fi.IsDir() {
			continue
		}
		if out[i], err = filepath.EvalSymlinks(p); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrResolve, p, err)
		}
	}
	return out, nil
}

// resolveScript prints, per argument, the real path of the directory it names or an empty line.
const resolveScript = `for p do if [ -n "$p" ] && [ -d "$p" ]; then d=$(cd -P -- "$p" && pwd -P) || exit 1; ` +
	`printf '%s\n' "$d"; else printf '\n'; fi; done`

// HostResolve resolves paths on a remote worker host through its runner; no answer, or a short one, is an error.
func HostResolve(r runtime.Runner) Resolve {
	return func(ctx context.Context, paths []string) ([]string, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: append([]string{"sh", "-c", resolveScript, "sh"}, paths...),
			Timeout: runtime.ToolTimeout})
		if err != nil {
			return nil, fmt.Errorf("%w on the worker host: %w", ErrResolve, err)
		}
		out, ok := strings.CutSuffix(string(res.Stdout), "\n")
		lines := strings.Split(out, "\n")
		if !ok || len(lines) != len(paths) {
			return nil, fmt.Errorf("%w: the worker host answered %d lines for %d paths", ErrResolve, len(lines), len(paths))
		}
		for _, l := range lines {
			if l != "" && !filepath.IsAbs(l) {
				return nil, fmt.Errorf("%w: the worker host answered %q, no absolute path", ErrResolve, l)
			}
		}
		return lines, nil
	}
}
