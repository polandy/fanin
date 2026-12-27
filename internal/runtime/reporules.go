package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// ErrRepoRules is returned when a settings file of the repository exists but its permission rules cannot be read
// (SCENARIOS MC-23).
var ErrRepoRules = errors.New("runtime: permission rules of the repository unusable")

// The files of a repository claude takes permission rules from, and git's files that lead to the main checkout.
const (
	repoSettings      = ".claude/settings.json"
	repoSettingsLocal = ".claude/settings.local.json"
	gitDirName        = ".git"
	gitDirPrefix      = "gitdir:"
)

// RepoRules are the deny and ask rules of a repository's own settings files, which an endpoint run does not load
// because of --setting-sources user; any other restriction in them refuses the start (SCENARIOS MC-23).
type RepoRules struct {
	Deny, Ask []string
}

// Empty reports whether there is no rule.
func (r RepoRules) Empty() bool { return len(r.Deny)+len(r.Ask) == 0 }

// HeadlessArgs hands the rules to a headless claude; nobody can answer there, so an ask rule denies.
func (r RepoRules) HeadlessArgs() []string {
	if r.Empty() {
		return nil
	}
	list, err := json.Marshal(slices.Concat(r.Ask, r.Deny))
	if err != nil { // a list of strings always encodes
		panic(err)
	}
	return []string{"--settings", `{"permissions":{"deny":` + string(list) + `}}`}
}

// readFile reads one file of the run's host; ok is false when it does not exist.
type readFile func(path string) (data []byte, ok bool, err error)

// LocalRepoRules reads the rules claude would load in dir on this host.
func LocalRepoRules(dir string) (RepoRules, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return RepoRules{}, fmt.Errorf("%w: %s: %w", ErrRepoRules, dir, err)
	}
	return repoRules(abs, readLocal)
}

// RemoteRepoRules reads the rules claude would load in dir on the host of run.
func RemoteRepoRules(ctx context.Context, run Runner, dir string) (RepoRules, error) {
	return repoRules(dir, func(p string) ([]byte, bool, error) {
		res, err := run.Run(ctx, Cmd{Argv: []string{"sh", "-c", readScript, "sh", p}, Timeout: ToolTimeout})
		var exit *ExitError
		if errors.As(err, &exit) && exit.Code == exitAbsent {
			return nil, false, nil
		}
		return res.Stdout, err == nil, err
	})
}

// exitAbsent is the exit code of readScript for a file that does not exist.
const exitAbsent = 66

// readScript prints a file; a dangling link and a directory it may not search are errors, not an absent file.
var readScript = `d=${1%/*}
if [ -d "$d" ] && [ ! -x "$d" ]; then echo "cannot search $d" >&2; exit 1; fi
[ -e "$1" ] || [ -L "$1" ] || exit ` + strconv.Itoa(exitAbsent) + `
cat -- "$1"`

func readLocal(p string) ([]byte, bool, error) {
	data, err := os.ReadFile(p)
	if (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) && !linked(p) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// linked reports whether p is there itself, such as a link to a missing file.
func linked(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// repoRules collects the rules of dir's two files and of the main checkout's local file, as claude 2.1.354 was
// measured to do; all paths in them are relative to dir.
func repoRules(dir string, read readFile) (RepoRules, error) {
	files := []string{path.Join(dir, repoSettings), path.Join(dir, repoSettingsLocal)}
	root, err := mainCheckout(dir, read)
	if err != nil {
		return RepoRules{}, err
	}
	if root != "" && root != path.Clean(dir) {
		files = append(files, path.Join(root, repoSettingsLocal))
	}
	var all RepoRules
	for _, file := range files {
		data, ok, err := read(file)
		if err != nil {
			return RepoRules{}, fmt.Errorf("%w: cannot read %s: %w; make it a readable file", ErrRepoRules, file, err)
		}
		if !ok {
			continue
		}
		deny, ask, err := permissionRules(data)
		if err != nil {
			return RepoRules{}, fmt.Errorf("%w: %s: %w; fix the file", ErrRepoRules, file, err)
		}
		all.Deny = append(all.Deny, anchored(deny, dir)...)
		all.Ask = append(all.Ask, anchored(ask, dir)...)
	}
	return all, nil
}

// mainCheckout is the checkout whose .git holds the repository of dir; empty outside a repository and in a submodule.
func mainCheckout(dir string, read readFile) (string, error) {
	for d := path.Clean(dir); ; d = path.Dir(d) {
		git := path.Join(d, gitDirName)
		if _, ok, err := read(path.Join(git, "HEAD")); err != nil {
			return "", fmt.Errorf("%w: cannot read %s: %w; make it readable", ErrRepoRules, git, err)
		} else if ok {
			return d, nil
		}
		link, ok, err := read(git)
		if err != nil {
			return "", fmt.Errorf("%w: cannot read %s: %w; repair the worktree", ErrRepoRules, git, err)
		}
		if ok {
			return linkedCheckout(d, link, read)
		}
		if d == path.Dir(d) {
			return "", nil
		}
	}
}

// linkedCheckout follows the .git file of the worktree at dir.
func linkedCheckout(dir string, link []byte, read readFile) (string, error) {
	target, ok := strings.CutPrefix(strings.TrimSpace(string(link)), gitDirPrefix)
	if !ok {
		return "", fmt.Errorf("%w: %s names no git directory; repair the worktree", ErrRepoRules, path.Join(dir, gitDirName))
	}
	gitDir := under(dir, strings.TrimSpace(target))
	common, ok, err := read(path.Join(gitDir, "commondir"))
	if err != nil {
		return "", fmt.Errorf("%w: cannot read the commondir of %s: %w; repair the worktree", ErrRepoRules, gitDir, err)
	}
	if !ok {
		return "", nil
	}
	if c := under(gitDir, strings.TrimSpace(string(common))); path.Base(c) == gitDirName {
		return path.Dir(c), nil
	}
	return "", nil
}

// under is p, taken from dir when it is relative.
func under(dir, p string) string {
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	return path.Join(dir, p)
}

// permissionRules are the deny and ask rules of a settings file; any other restriction in it is an error. The
// keys are matched exactly, as claude does.
func permissionRules(data []byte) (deny, ask []string, err error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil, nil
	}
	var top, perms map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, nil, fmt.Errorf("no JSON object: %w", err)
	}
	for _, f := range []struct {
		key  string
		from *map[string]json.RawMessage
		to   any
	}{{"permissions", &top, &perms}, {"deny", &perms, &deny}, {"ask", &perms, &ask}} {
		raw, ok := (*f.from)[f.key]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, f.to); err != nil {
			return nil, nil, fmt.Errorf("%s has the wrong type: %w", f.key, err)
		}
	}
	return deny, ask, checkRestrictions(top, perms)
}

var (
	// pathRule is a rule on a file path.
	pathRule = regexp.MustCompile(`(?s)^(Read|Edit|Write|MultiEdit|NotebookEdit|NotebookRead|Glob|Grep|LS)\((.*)\)$`)
	// exemption is a path that takes files out of the rules before it.
	exemption = regexp.MustCompile(`^(\./)*!`)
	// globChars would not match themselves in a rule; ? matches any character.
	globChars = strings.NewReplacer("[", "?", "]", "?", `\`, "?")
)

// anchored makes rules mean the same outside their file: /x there is relative to dir, elsewhere it is not. An
// exemption is dropped, since in one list with other rules it would also lift theirs.
func anchored(rules []string, dir string) []string {
	var out []string
	for _, r := range rules {
		if m := pathRule.FindStringSubmatch(r); m != nil {
			switch p := m[2]; {
			case exemption.MatchString(p):
				continue
			case strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//"):
				r = m[1] + "(/" + globChars.Replace(path.Clean(dir)) + p + ")"
			}
		}
		out = append(out, r)
	}
	return out
}
