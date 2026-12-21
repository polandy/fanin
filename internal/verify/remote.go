package verify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
)

// ErrNoHostRunner is a remote project whose host has no runner; no command ran.
var ErrNoHostRunner = errors.New("verify: no runner for the project's host")

// HostRunners returns the runner that runs commands on the named remote host; an unknown host is an error.
type HostRunners func(host string) (runtime.Runner, error)

// missingExit is the exit code of the remote read scripts for a path that does not exist; any other code is a failure.
const missingExit = 44

// readScript prints the file $1; exit missingExit when it is missing.
const readScript = `[ -e "$1" ] || exit 44; cat -- "$1"`

// listScript prints the names of the plain files in the directory $1; exit missingExit when it is missing.
const listScript = `[ -d "$1" ] || exit 44; for f in "$1"/*; do [ -f "$f" ] && echo "${f##*/}"; done; exit 0`

func isRemote(p config.Project) bool { return p.Host != "" && p.Host != config.HostLocal }

// runner is the runner of p's host: the local one, or the host's over ssh (RH-18).
func (s *Service) runner(p config.Project) (runtime.Runner, error) {
	if !isRemote(p) {
		return s.d.Runner, nil
	}
	if s.d.Hosts == nil {
		return nil, fmt.Errorf("%w: project %q host %q; set the host's keys in hosts.yaml", ErrNoHostRunner, p.Name, p.Host)
	}
	r, err := s.d.Hosts(p.Host)
	if err != nil {
		return nil, fmt.Errorf("%w: project %q host %q: %w", ErrNoHostRunner, p.Name, p.Host, err)
	}
	return r, nil
}

// readFile reads a repo file of the worktree where the worktree is; a missing file is fs.ErrNotExist.
func (s *Service) readFile(ctx context.Context, r runtime.Runner, p config.Project, tree string) func(string) ([]byte, error) {
	if !isRemote(p) {
		return func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(tree, rel)) }
	}
	return func(rel string) ([]byte, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", readScript, "sh", rel}, Dir: tree, Timeout: scopeDiffTimeout})
		return remoteRead(res, err, rel)
	}
}

// listDir lists the files of a worktree directory where the worktree is; a missing one is fs.ErrNotExist.
func (s *Service) listDir(ctx context.Context, r runtime.Runner, p config.Project, tree string) func(string) ([]string, error) {
	if !isRemote(p) {
		return func(dir string) ([]string, error) { return scope.ListDir(filepath.Join(tree, dir)) }
	}
	return func(dir string) ([]string, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"sh", "-c", listScript, "sh", dir}, Dir: tree,
			Timeout: scopeDiffTimeout})
		if _, err := remoteRead(res, err, dir); err != nil {
			return nil, err
		}
		var out []string
		for n := range strings.SplitSeq(string(res.Stdout), "\n") {
			if n != "" {
				out = append(out, n)
			}
		}
		return out, nil
	}
}

// remoteRead is the stdout of a remote read; only the missingExit code is a missing path, any other failure stays an error.
func remoteRead(res runtime.Result, err error, path string) ([]byte, error) {
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return res.Stdout, nil
	case errors.As(err, &exit) && exit.Code == missingExit:
		return nil, fmt.Errorf("verify: read %s on the host: %w", path, fs.ErrNotExist)
	}
	return nil, fmt.Errorf("verify: read %s on the host: %w", path, err)
}
