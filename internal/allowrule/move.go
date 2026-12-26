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
	"strconv"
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

// MaxTreeEntries is the most entries a tree form's directory may hold; a larger one is refused.
const MaxTreeEntries = 10000

var (
	rmOptions = []string{"", "-f", "-r", "-rf"}
	mvOptions = []string{"", "-n", "-f"}
)

// pathWord is one literal path: no shell character, quote, glob, ~, backslash or leading dash.
var pathWord = regexp.MustCompile(`^[A-Za-z0-9._/+@,][A-Za-z0-9._/+@,=%:-]*$`)

// ErrResolve is a path resolution that gave no usable answer.
var ErrResolve = errors.New("allowrule: cannot resolve paths")

// ErrList is a directory listing that gave no usable answer.
var ErrList = errors.New("allowrule: cannot list the directory")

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

// List returns every entry below dir on the worker's host, slash-separated relative to it; more than limit entries or
// an unreadable one is an error.
type List func(ctx context.Context, dir string, limit int) ([]string, error)

// Host resolves and lists paths on the worker's host; a missing function refuses what needs it.
type Host struct {
	Resolve Resolve
	List    List
}

// Local is fanind's own host.
var Local = Host{Resolve: LocalResolve, List: LocalList}

// OnHost is a remote worker host reached through its runner.
func OnHost(r runtime.Runner) Host { return Host{Resolve: HostResolve(r), List: HostList(r)} }

// IsMove reports whether a Bash command starts with the rm or mv word, so a move form may apply.
func IsMove(input string) bool {
	word, _, _ := strings.Cut(input, " ")
	return word == cmdRm || word == cmdMv
}

// Moves reports whether a Bash command is one literal rm or mv form whose every path, its parent resolved, lies
// strictly inside the worktree or the temp directory, not at or below .git and clear of the guarded globs, in any
// case; a directory of a tree form is judged by every entry below it.
func Moves(ctx context.Context, tool, input string, pl Places, host Host) bool {
	if tool != bashTool || host.Resolve == nil {
		return false
	}
	args, mv, ok := parseMove(input)
	if !ok {
		return false
	}
	ask := []string{pl.Worktree, pl.Scratch}
	for _, a := range args {
		p, ok := absPath(a, pl.Cwd)
		if !ok {
			return false
		}
		ask = append(ask, filepath.Dir(p), p)
	}
	real, err := host.Resolve(ctx, ask)
	if err != nil || len(real) != len(ask) {
		return false
	}
	m := mover{wt: real[0], scratch: real[1], guarded: pl.Guarded}
	at, dirs, ok := m.place(ask[2:], real[2:])
	if !ok {
		return false
	}
	if mv {
		final := at[1]
		if dirs[1] != "" {
			final = filepath.Join(dirs[1], filepath.Base(at[0]))
		}
		return m.placed(final) && (dirs[0] == "" || m.treeClear(ctx, host, at[0], final))
	}
	if !strings.HasPrefix(input, cmdRm+" -r") {
		return true
	}
	for i, p := range at {
		if dirs[i] != "" && !m.treeClear(ctx, host, p) {
			return false
		}
	}
	return true
}

// place takes the asked parent and path pairs with their resolved answers to where each path is and, when it names a
// directory, that directory's real path; a parent that does not resolve or a path not placed refuses.
func (m mover) place(ask, real []string) (at, dirs []string, ok bool) {
	for i := 0; i < len(ask); i += 2 {
		if real[i] == "" {
			return nil, nil, false
		}
		p := filepath.Join(real[i], filepath.Base(ask[i+1]))
		if !m.placed(p) {
			return nil, nil, false
		}
		at, dirs = append(at, p), append(dirs, real[i+1])
	}
	return at, dirs, true
}

// treeClear reports whether every entry below dir on the host, taken below each of roots, is placed.
func (m mover) treeClear(ctx context.Context, host Host, dir string, roots ...string) bool {
	if host.List == nil {
		return false
	}
	entries, err := host.List(ctx, dir, MaxTreeEntries)
	if err != nil {
		return false
	}
	for _, root := range append([]string{dir}, roots...) {
		for _, e := range entries {
			if !m.placed(filepath.Join(root, filepath.FromSlash(e))) {
				return false
			}
		}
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

// mover holds the resolved roots and the guarded globs of one decision.
type mover struct {
	wt, scratch string
	guarded     []string
}

// placed reports whether p lies strictly inside wt or scratch, not at or below .git and, in wt, clear of the guarded
// globs; .git compares lower-cased, as a case-insensitive file system does, and a glob meets either the path as
// written or both lower-cased, so a negated class still guards.
func (m mover) placed(p string) bool {
	for _, root := range []string{m.wt, m.scratch} {
		rel, ok := below(root, p)
		lower := strings.ToLower(rel)
		if !ok || slices.Contains(strings.Split(lower, "/"), gitDir) {
			continue
		}
		if root == m.wt && slices.ContainsFunc(m.guarded, func(g string) bool {
			return pathglob.Intersects(g, rel) || pathglob.Intersects(strings.ToLower(g), lower)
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

// LocalList lists a directory on fanind's own host without following a symlink below it.
func LocalList(_ context.Context, dir string, limit int) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if len(out) == limit {
			return fmt.Errorf("more than %d entries", limit)
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrList, dir, err)
	}
	return out, nil
}

// listScript prints every entry below $1, find's errors included, at most $2 lines.
const listScript = `cd -P -- "$1" || exit 1; find . -mindepth 1 2>&1 | head -n "$2"`

// HostList lists a directory on a remote worker host through its runner; a line that is no entry is an error.
func HostList(r runtime.Runner) List {
	return func(ctx context.Context, dir string, limit int) ([]string, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", listScript, "sh", dir, strconv.Itoa(limit + 1)},
			Timeout: runtime.ToolTimeout})
		if err != nil {
			return nil, fmt.Errorf("%w %s on the worker host: %w", ErrList, dir, err)
		}
		if len(res.Stdout) == 0 {
			return nil, nil
		}
		body, ok := strings.CutSuffix(string(res.Stdout), "\n")
		lines := strings.Split(body, "\n")
		if !ok || len(lines) > limit {
			return nil, fmt.Errorf("%w %s: the worker host answered no complete list of at most %d entries", ErrList, dir, limit)
		}
		for i, l := range lines {
			if lines[i], ok = strings.CutPrefix(l, "./"); !ok {
				return nil, fmt.Errorf("%w %s: the worker host answered %q", ErrList, dir, l)
			}
		}
		return lines, nil
	}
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
