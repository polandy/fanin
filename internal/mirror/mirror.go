// Package mirror keeps the control-side bare mirror of a remote project and feeds its base refs to the host's clone
// (RH-8): the host holds no credential, so fanind fetches from origin and pushes refs/remotes/origin/* over ssh.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/worktree"
)

// The git words and ref prefixes of a feed.
const (
	gitProgram   = "git"
	probeProgram = "true"
	quietFlag    = "--quiet"
	remoteName   = "origin"
	headsPrefix  = "refs/heads/"
	remotePrefix = "refs/remotes/origin/"
	// EnvSSHCommand is the git variable that makes the feed push use the host runner's ssh options.
	EnvSSHCommand = "GIT_SSH_COMMAND"
	// MirrorSuffix names a project's bare repo under the mirror directory.
	MirrorSuffix = ".git"
	dirPerm      = 0o700
	// lsRemoteMissing is the exit code of `git ls-remote --exit-code` for a ref that does not exist.
	lsRemoteMissing = 2
)

var (
	// ErrFeed is a mirror or feed step that failed; the start of the run is blocked, never read as a stale base.
	ErrFeed = errors.New("mirror: feed failed")
	// ErrRefused is a ref name the feed will not write: only branch names under refs/remotes/origin/ are fed.
	ErrRefused = errors.New("mirror: ref refused")
	// ErrNoMirror is a missing mirror with no origin URL to clone it from.
	ErrNoMirror = errors.New("mirror: no mirror")
)

// Host is the worker host a feed pushes to.
type Host struct {
	Name    string
	Address string
	// Runner runs git on the host.
	Runner runtime.Runner
	// SSHCommand is the ssh command line of the host runner, for GIT_SSH_COMMAND.
	SSHCommand string
}

// Feeder fetches a remote project's mirror and pushes its base refs to the host's clone.
type Feeder struct {
	// Local runs git on the control host.
	Local runtime.Runner
	// Host returns the host named in a project; an error fails the feed.
	Host func(name string) (Host, error)
	// Dir is the mirror path of a project.
	Dir func(p config.Project) string
	// Origin is the URL a missing mirror is cloned from; empty means the mirror must exist.
	Origin func(p config.Project) string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Path is the mirror of project on host h: <state>/<mirror_dir>/<project>.git (RH-6).
func Path(state string, h config.Host, project string) string {
	dir := h.MirrorDir
	if dir == "" {
		dir = config.DefaultMirrorDirPrefix + h.Name
	}
	return filepath.Join(state, dir, project+MirrorSuffix)
}

// Feed fetches origin's base and each branch into the mirror, then pushes those refs to refs/remotes/origin/ of
// p's clone on its host, never to refs/heads. A step that fails is an error wrapping ErrFeed (and
// sshexec.ErrHostUnreachable when the host is down); nothing is prepared after it (RH-8, RH-10). A branch origin
// lacks is worktree.ErrBranchMissing too (SP-41).
func (f *Feeder) Feed(ctx context.Context, p config.Project, base string, branches ...string) error {
	names := append([]string{base}, branches...)
	for _, n := range names {
		if err := checkRef(n); err != nil {
			return fmt.Errorf("%w: project %s: %w", ErrFeed, p.Name, err)
		}
	}
	host, err := f.Host(p.Host)
	if err != nil {
		return fmt.Errorf("%w: project %s: host %s: %w; set the host's keys in hosts.yaml", ErrFeed, p.Name, p.Host, err)
	}
	// git init is idempotent: it creates a missing clone and proves the host answers.
	if _, err := host.Runner.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "init", "-q", p.Path},
		Timeout: runtime.GitLimit("init")}); err != nil {
		return fmt.Errorf("%w: project %s: host %s: init %s: %w; fix: check the host's ssh access and the clone path", ErrFeed,
			p.Name, host.Name, p.Path, err)
	}
	dir := f.Dir(p)
	lock := f.lock(dir)
	lock.Lock()
	defer lock.Unlock()
	if err := f.ensure(ctx, p, host, dir); err != nil {
		return err
	}
	fetch := []string{gitProgram, "-C", dir, "fetch", quietFlag, remoteName}
	push := []string{gitProgram, "-C", dir, "push", quietFlag, host.Address + ":" + p.Path}
	for _, n := range names {
		fetch = append(fetch, "+"+headsPrefix+n+":"+remotePrefix+n)
		push = append(push, "+"+remotePrefix+n+":"+remotePrefix+n)
	}
	if _, err := f.Local.Run(ctx, runtime.Cmd{Argv: fetch, Timeout: runtime.GitLimit("fetch")}); err != nil {
		gone, askErr := f.missing(ctx, dir, branches, err)
		if askErr != nil {
			return fmt.Errorf("%w: project %s: ask origin for its branches: %w; the fetch into %s failed: %w", ErrFeed,
				p.Name, askErr, dir, err)
		}
		if gone != "" {
			return fmt.Errorf("%w: %w: project %s: origin has no branch %s: %w; fix: push it", ErrFeed,
				worktree.ErrBranchMissing, p.Name, gone, err)
		}
		return fmt.Errorf("%w: project %s: fetch origin into %s: %w; fix: check the control host's git credential", ErrFeed,
			p.Name, dir, err)
	}
	if _, err := f.Local.Run(ctx, runtime.Cmd{Argv: push, Timeout: runtime.GitLimit("push"),
		Env: []string{EnvSSHCommand + "=" + host.SSHCommand}}); err != nil {
		// git hides ssh's exit code, so ask the host runner whether the host still answers (RH-10).
		if _, probeErr := host.Runner.Run(ctx, runtime.Cmd{Argv: []string{probeProgram}, Timeout: runtime.ToolTimeout}); errors.Is(probeErr, sshexec.ErrHostUnreachable) {
			err = errors.Join(probeErr, err)
		}
		return fmt.Errorf("%w: project %s: push the base to host %s (%s): %w; fix: check the host's ssh access and clone path", ErrFeed,
			p.Name, host.Name, host.Address, err)
	}
	return nil
}

// missing is the first of branches origin says it does not have after the fetch failed with fetchErr, else "". Only
// that answer counts: after a network error nothing is asked, one while asking is returned, and any other failure to
// ask is no answer (SP-41).
func (f *Feeder) missing(ctx context.Context, dir string, branches []string, fetchErr error) (string, error) {
	if runtime.IsNetworkError(fetchErr) {
		return "", nil
	}
	for _, b := range branches {
		_, err := f.Local.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", dir, "ls-remote", "--exit-code",
			remoteName, headsPrefix + b}, Timeout: runtime.GitLimit("ls-remote")})
		var exit *runtime.ExitError
		if errors.As(err, &exit) && exit.Code == lsRemoteMissing {
			return b, nil
		}
		if runtime.IsNetworkError(err) {
			return "", err
		}
	}
	return "", nil
}

// ensure makes the bare mirror at dir: an existing one stays, a missing one is cloned from the origin URL.
func (f *Feeder) ensure(ctx context.Context, p config.Project, host Host, dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: project %s: stat the mirror %s: %w; fix its permissions", ErrFeed, p.Name, dir, err)
	}
	url := ""
	if f.Origin != nil {
		url = f.Origin(p)
	}
	if url == "" {
		return fmt.Errorf("%w: project %s has no mirror at %s; run `git clone --bare <origin url> %s` once", ErrNoMirror, p.Name, dir, dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), dirPerm); err != nil {
		return fmt.Errorf("%w: project %s: make %s: %w; fix its permissions", ErrFeed, p.Name, filepath.Dir(dir), err)
	}
	if _, err := f.Local.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "clone", "--bare", quietFlag, url, dir},
		Timeout: runtime.GitLimit("clone")}); err != nil {
		return fmt.Errorf("%w: project %s: clone %s for host %s: %w; fix: check the control host's git credential and the URL", ErrFeed,
			p.Name, url, host.Name, err)
	}
	return nil
}

func (f *Feeder) lock(dir string) *sync.Mutex {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	l, ok := f.locks[dir]
	if !ok {
		l = &sync.Mutex{}
		f.locks[dir] = l
	}
	return l
}

// checkRef refuses anything but a plain branch name, so no refspec can name refs/heads or a second ref.
func checkRef(name string) error {
	switch {
	case name == "", strings.HasPrefix(name, "refs/"), strings.HasPrefix(name, "+"), strings.HasPrefix(name, "-"),
		strings.ContainsAny(name, ": \t\n~^?*[\\"), strings.Contains(name, ".."):
		return fmt.Errorf("%w: %q is not a branch name; feed only branch names, written to %s<name>", ErrRefused, name, remotePrefix)
	}
	return nil
}
