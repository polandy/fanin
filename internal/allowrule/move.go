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
	"unicode"

	"github.com/polandy/fanin/internal/pathglob"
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

// ErrNonASCII is a listed name with a non-ASCII character, which a case-insensitive host may fold onto another name.
var ErrNonASCII = errors.New("allowrule: a name below the directory holds a non-ASCII character")

// asciiNames refuses entries of dir with a non-ASCII character.
func asciiNames(dir string, entries []string) error {
	for _, e := range entries {
		if strings.ContainsFunc(e, func(r rune) bool { return r > unicode.MaxASCII }) {
			return fmt.Errorf("%w: %q in %s; a person decides, or rename it to ASCII", ErrNonASCII, e, dir)
		}
	}
	return nil
}

// Places are the directories a move or delete may touch: the task's worktree and the run's temp directory, either
// empty when the run has none, the hook's working directory for relative paths, and the guarded globs of the worktree.
type Places struct {
	Cwd      string
	Worktree string
	Scratch  string
	// Guarded are the guard and owner globs, relative to the worktree root.
	Guarded []string
}

// LinkAnswer is a Resolve answer for a path that is a symlink naming no directory.
const LinkAnswer = "symlink"

// Resolve returns, for each path on the worker's host, the real path of the directory it names, LinkAnswer for a
// symlink to a file, "" when it names none; an error refuses.
type Resolve func(ctx context.Context, paths []string) ([]string, error)

// Listing is every entry below a directory, slash-separated relative to it, and whether any of them is a symlink.
type Listing struct {
	Entries []string
	Link    bool
}

// List lists dir on the worker's host; more than limit entries, an unreadable one, or a symlink below it to a
// directory or that does not resolve is an error.
type List func(ctx context.Context, dir string, limit int) (Listing, error)

// Host resolves and lists paths on the worker's host; a missing function refuses what needs it.
type Host struct {
	Resolve Resolve
	List    List
}

// Local is fanind's own host.
var Local = Host{Resolve: LocalResolve, List: LocalList}

// IsMove reports whether a Bash command starts with the rm or mv word, so a move form may apply.
func IsMove(input string) bool {
	word, _, _ := strings.Cut(input, " ")
	return word == cmdRm || word == cmdMv
}

// Moves reports whether a Bash command is one literal rm or mv form whose every path, its parent resolved, lies
// strictly inside the worktree or the temp directory, not at or below .git and clear of the guarded globs, in any
// case; a directory of a tree form is judged by every entry below it. An mv into an existing directory, of a symlink
// or of a tree that holds one is refused.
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
	m := mover{wt: real[0], scratch: real[1], lexWt: pl.Worktree, lexScratch: pl.Scratch, guarded: anyClass(pl.Guarded)}
	at, dirs, links, ok := m.place(ask[2:], real[2:])
	if !ok {
		return false
	}
	if mv {
		return !dirs[1] && !links[0] && (!dirs[0] || m.treeClear(ctx, host, at[0], true, at[1]))
	}
	if !strings.HasPrefix(input, cmdRm+" -r") {
		return true
	}
	for i, p := range at {
		if dirs[i] && !m.treeClear(ctx, host, p, false) {
			return false
		}
	}
	return true
}

// place takes the asked parent and path pairs with their resolved answers to where each path is and whether it names
// a directory or is a symlink to a file. A parent must resolve to exactly where it lies below its root and a directory
// path to itself, so a symlink to a directory as the path or as any component below a root refuses, as does a path
// not placed.
func (m mover) place(ask, real []string) (at []string, dirs, links []bool, ok bool) {
	for i := 0; i < len(ask); i += 2 {
		parent, ok := m.under(ask[i])
		if !ok || real[i] != parent {
			return nil, nil, nil, false
		}
		p := filepath.Join(parent, filepath.Base(ask[i+1]))
		link := real[i+1] == LinkAnswer
		dir := real[i+1] != "" && !link
		if !m.placed(p) || dir && real[i+1] != p {
			return nil, nil, nil, false
		}
		at, dirs, links = append(at, p), append(dirs, dir), append(links, link)
	}
	return at, dirs, links, true
}

// under is p, at or below a root as given or as resolved, moved below the resolved root.
func (m mover) under(p string) (string, bool) {
	for _, r := range [][2]string{{m.lexWt, m.wt}, {m.lexScratch, m.scratch}} {
		for _, base := range r {
			if r[1] == "" || base == "" {
				continue
			}
			if rel, err := filepath.Rel(base, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
				return filepath.Join(r[1], rel), true
			}
		}
	}
	return "", false
}

// treeClear reports whether every entry below dir on the host, taken below each of roots, is placed, and with noLinks
// whether none of them is a symlink.
func (m mover) treeClear(ctx context.Context, host Host, dir string, noLinks bool, roots ...string) bool {
	if host.List == nil {
		return false
	}
	tree, err := host.List(ctx, dir, MaxTreeEntries)
	if err != nil || noLinks && tree.Link {
		return false
	}
	for _, root := range append([]string{dir}, roots...) {
		for _, e := range tree.Entries {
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

// absPath is word made absolute against cwd; a relative word needs a clean absolute cwd that is one literal path word,
// since the cwd reaches the worker host's command line.
func absPath(word, cwd string) (string, bool) {
	if filepath.IsAbs(word) {
		return word, true
	}
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd || !pathWord.MatchString(cwd) {
		return "", false
	}
	return filepath.Join(cwd, word), true
}

// mover holds the resolved roots, the roots as given and the guarded globs of one decision.
type mover struct {
	wt, scratch       string
	lexWt, lexScratch string
	guarded           []string
}

// placed reports whether p lies strictly inside wt or scratch, not at or below .git and, in wt, clear of the guarded
// globs; .git compares lower-cased, as a case-insensitive file system does, and a glob, its classes read as any
// character, meets either the path as written or both lower-cased.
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

// anyClass is globs with each character class read as "?": a case-insensitive host may hold the path in a case the
// class, negated or a range such as [A-z], does not name, so a class guards every character.
func anyClass(globs []string) []string {
	out := make([]string, len(globs))
	for i, g := range globs {
		var b strings.Builder
		for j := 0; j < len(g); j++ {
			switch end := classEnd(g, j); {
			case g[j] == '\\' && j+1 < len(g):
				b.WriteString(g[j : j+2])
				j++
			case end > 0:
				b.WriteByte('?')
				j = end
			default:
				b.WriteByte(g[j])
			}
		}
		out[i] = b.String()
	}
	return out
}

// classEnd is the index of the ] that closes a class opened at g[j], escapes skipped; 0 when g[j] opens none.
func classEnd(g string, j int) int {
	if g[j] != '[' {
		return 0
	}
	for k := j + 1; k < len(g); k++ {
		switch {
		case g[k] == '\\':
			k++
		case g[k] == ']' && k > j+1:
			return k
		}
	}
	return 0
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
			if _, lerr := os.Lstat(p); lerr == nil {
				return nil, fmt.Errorf("%w: %s is a symlink that does not resolve", ErrResolve, p)
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrResolve, p, err)
		}
		if !fi.IsDir() {
			li, err := os.Lstat(p)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrResolve, p, err)
			}
			if li.Mode()&fs.ModeSymlink != 0 {
				out[i] = LinkAnswer
			}
			continue
		}
		if out[i], err = filepath.EvalSymlinks(p); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrResolve, p, err)
		}
	}
	return out, nil
}

// LocalList lists a directory on fanind's own host.
func LocalList(_ context.Context, dir string, limit int) (Listing, error) {
	var out Listing
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if len(out.Entries) == limit {
			return fmt.Errorf("more than %d entries", limit)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(p); err != nil || fi.IsDir() {
				return fmt.Errorf("%s is a symlink to a directory or does not resolve", p)
			}
			out.Link = true
		}
		rel, err := filepath.Rel(dir, p)
		out.Entries = append(out.Entries, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		return Listing{}, fmt.Errorf("%w: %s: %w", ErrList, dir, err)
	}
	if err := asciiNames(dir, out.Entries); err != nil {
		return Listing{}, err
	}
	return out, nil
}
