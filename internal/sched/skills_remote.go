package sched

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Remote run files and skills on a worker host (spec: docs/dev/spec/remote-hosts.md, "Run files").

// HostFS is one worker host's runner with its atomic file helpers; *sshexec.Runner is the real one (RH-1, RH-11).
type HostFS interface {
	runtime.Runner
	WriteFile(ctx context.Context, path string, data []byte, perm uint32) error
	ReadFile(ctx context.Context, path string) (data []byte, ok bool, err error)
}

// RemoteHost is a worker host's side of Files: its runner and the hosts.yaml keys the run files name (RH-5).
type RemoteHost struct {
	FS         HostFS
	FaninPath  string
	Workdir    string
	TunnelPort int
}

// ErrNoRemoteHost is a project whose host Files has no worker host entry for; Prepare fails closed.
var ErrNoRemoteHost = errors.New("sched: no worker host for the project's host")

// Remote run constants (RH-11, RH-21).
const (
	// RemoteRunsDir is the directory of a host's workdir that holds one run directory per run.
	RemoteRunsDir = "runs"
	// PushToolName is the worker MCP tool a remote run delivers its branch with (RH-21).
	PushToolName = faninmcp.ToolPush
	// RemotePromptNote is appended to a remote run's prompt: the host holds no credential and cannot push.
	RemotePromptNote = "This run is on a remote host with no forge or git credential: `git push` and `gh` are denied " +
		"and `git fetch` fails by design (fanind feeds `origin/<base>`). When your branch is ready, call the " +
		PushToolName + " tool with your branch name (and the PR title and body on the first push); fanind pushes it " +
		"without force and opens or reuses the PR. To correct the PR text later, call it again with the whole new body " +
		"(and the title); that needs no new commit."
	loopbackHost = "http://127.0.0.1:"
	dirModeArg   = "umask 077; mkdir -p -- \"$1\""
	untarArg     = "mkdir -p -- \"$1\" && tar -xf - -C \"$1\""
	shellName    = "sh"
	// testFailed is the exit code of test(1) for a condition that does not hold.
	testFailed = 1
)

// ErrRunDirPath is a remote run directory that is no direct child of <workdir>/runs; nothing is deleted (RH-26).
var ErrRunDirPath = errors.New("sched: refused run directory path")

// deniedRemote are the extra rules of a remote run: the host cannot push; fanind delivers (RH-21).
var deniedRemote = []string{"Bash(git push *)", "Bash(gh *)", "Bash(git remote *)"}

// isRemote reports whether p runs on a worker host other than this one.
func isRemote(p config.Project) bool { return p.Host != "" && p.Host != config.HostLocal }

// remoteOf is the worker host entry of p's host.
func (f Files) remoteOf(p config.Project) (RemoteHost, error) {
	h, ok := f.Remotes[p.Host]
	if !ok || h.FS == nil {
		return RemoteHost{}, fmt.Errorf("%w: project %s, host %s; add the host's fanin_path, workdir and tunnel_port to hosts.yaml",
			ErrNoRemoteHost, p.Name, p.Host)
	}
	return h, nil
}

// withRemoteNote appends RemotePromptNote to the prompt of a project on a remote host (RH-21).
func withRemoteNote(p config.Project, text string) string {
	if !isRemote(p) {
		return text
	}
	return text + "\n\n" + RemotePromptNote
}

// runTarget is where a run's files go and what they name.
type runTarget struct {
	dir, cmd, url string
	deny          []string
	remote        RemoteHost
}

// target creates the run directory, on the host for a remote project, and returns what the files name.
func (f Files) target(ctx context.Context, p config.Project, run model.Run) (runTarget, error) {
	if !isRemote(p) {
		dir := f.RunDir(run.ID)
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return runTarget{}, fmt.Errorf("sched: create the run directory of %s: %w; make %s writable", run.ID, err,
				f.Dir)
		}
		return runTarget{dir: dir, cmd: f.Command, url: f.DaemonURL, deny: deniedClaude}, nil
	}
	remote, err := f.remoteOf(p)
	if err != nil {
		return runTarget{}, err
	}
	dir := path.Join(remote.Workdir, RemoteRunsDir, string(run.ID))
	if _, err := remote.FS.Run(ctx, runtime.Cmd{Argv: []string{shellName, "-c", dirModeArg, shellName, dir},
		Timeout: runtime.ToolTimeout}); err != nil {
		return runTarget{}, fmt.Errorf("sched: create the run directory %s of %s on host %s: %w", dir, run.ID, p.Host, err)
	}
	return runTarget{dir: dir, cmd: remote.FaninPath, url: loopbackHost + strconv.Itoa(remote.TunnelPort),
		deny: append(slices.Clone(deniedClaude), deniedRemote...), remote: remote}, nil
}

// remoteRunDir is the directory of run below workdir on host. A workdir that is not absolute and a run ID that is not
// one plain name are ErrRunDirPath, so no removal can leave <workdir>/runs/.
func remoteRunDir(host, workdir string, run model.RunID) (string, error) {
	runs := path.Join(workdir, RemoteRunsDir)
	dir := path.Join(runs, string(run))
	if !path.IsAbs(workdir) || path.Dir(dir) != runs || dir != runs+"/"+string(run) {
		return "", fmt.Errorf("%w: run %q below workdir %q of host %s; fix workdir in hosts.yaml or delete the directory by hand",
			ErrRunDirPath, run, workdir, host)
	}
	return dir, nil
}

// RemoveRemoteRunDir deletes the run directory of run on p's host and checks that it is gone; its path is built from
// the host's workdir and the run ID alone.
func (f Files) RemoveRemoteRunDir(ctx context.Context, p config.Project, run model.RunID) error {
	remote, err := f.remoteOf(p)
	if err != nil {
		return err
	}
	dir, err := remoteRunDir(p.Host, remote.Workdir, run)
	if err != nil {
		return err
	}
	if _, err := remote.FS.Run(ctx, runtime.Cmd{Argv: []string{"rm", "-rf", "--", dir}, Timeout: runtime.ToolTimeout}); err != nil {
		return fmt.Errorf("sched: remove the run directory %s on host %s: %w", dir, p.Host, err)
	}
	_, err = remote.FS.Run(ctx, runtime.Cmd{Argv: []string{"test", "!", "-e", dir}, Timeout: runtime.ToolTimeout})
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code == testFailed {
		return fmt.Errorf("sched: the run directory %s on host %s is still there after the delete; delete it by hand", dir, p.Host)
	}
	if err != nil {
		return fmt.Errorf("sched: check that the run directory %s on host %s is gone: %w", dir, p.Host, err)
	}
	return nil
}

// put writes the JSON of v as name into the run directory: on the host for a remote run, whose MCP config also gets a
// local copy, else here. The host is written first, so a failed host leaves no live local run.
func (f Files) put(ctx context.Context, p config.Project, remote RemoteHost, dir, name, what string, run model.RunID,
	v any) error {
	if !isRemote(p) {
		return f.writeJSON(filepath.Join(dir, name), what, run, v)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("sched: encode the %s of %s: %w", what, run, err)
	}
	if err := remote.FS.WriteFile(ctx, path.Join(dir, name), data, filePerm); err != nil {
		return fmt.Errorf("sched: write the %s of %s on host %s: %w", what, run, p.Host, err)
	}
	if name != MCPConfigName {
		return nil
	}
	local := f.RunDir(run)
	if err := os.MkdirAll(local, dirPerm); err != nil {
		return fmt.Errorf("sched: create the run directory of %s: %w; make %s writable", run, err, f.Dir)
	}
	return f.writeData(filepath.Join(local, name), what+" copy", run, data)
}

// CopySkills copies the skills directory localDir to skills.Dir(worktree) on p's host as a tar stream through the
// host runner and returns that remote directory (RH-11).
func (f Files) CopySkills(ctx context.Context, p config.Project, localDir, worktree string) (string, error) {
	remote, err := f.remoteOf(p)
	if err != nil {
		return "", err
	}
	archive, err := tarDir(localDir)
	if err != nil {
		return "", err
	}
	target := skills.Dir(worktree)
	if _, err := remote.FS.Run(ctx, runtime.Cmd{Argv: []string{shellName, "-c", untarArg, shellName, target},
		Stdin: archive, Timeout: runtime.ToolTimeout}); err != nil {
		return "", fmt.Errorf("sched: copy the skills %s to %s on host %s: %w", localDir, target, p.Host, err)
	}
	return target, nil
}

// tarDir returns the tar stream of dir's files, named relative to dir.
func tarDir(dir string) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || file == dir {
			return err
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil || !info.Mode().IsRegular() {
			return err
		}
		fh, err := os.Open(file)
		if err != nil {
			return err
		}
		defer fh.Close()
		_, err = io.Copy(tw, fh)
		return err
	})
	if err == nil {
		err = tw.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("sched: pack the skills directory %s: %w", dir, err)
	}
	return buf.Bytes(), nil
}
