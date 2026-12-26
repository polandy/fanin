// Package sshexec is the host-bound runtime.Runner: it runs every argv on one remote host over ssh.
package sshexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
)

// The ssh program, its fixed options and the exit code ssh itself uses for a connection error.
const (
	Program = "ssh"
	// ExitConnect is the exit code ssh returns when it could not connect, authenticate or keep the connection.
	ExitConnect = 255
	// ConnectTimeoutSeconds is the default ssh ConnectTimeout in seconds.
	ConnectTimeoutSeconds = "15"
	// exitMissing is the shell's exit code for a program that is not found.
	exitMissing = 127
	// exitNoFile is the exit code of the ReadFile script for a file that does not exist.
	exitNoFile = 66
	// tmpSuffix names the sibling file WriteFile fills before the rename.
	tmpSuffix = ".tmp."
	// remoteShell is the program that runs the file scripts on the host.
	remoteShell = "sh"
	// permMask keeps a written file's permission bits.
	permMask = 0o7777
	// ControlPersist is how long a control_master connection outlives its last call (RH-3).
	ControlPersist = "10m"
	// socketDir holds the control sockets under the state dir.
	socketDir     = "ssh"
	socketSuffix  = ".sock"
	socketDirPerm = 0o700
)

// ErrHostUnreachable matches a call whose ssh could not reach the host (exit 255).
var ErrHostUnreachable = errors.New("sshexec: host unreachable")

const writeScript = `umask 077; tmp="$1` + tmpSuffix + `$$"; cat > "$tmp" && chmod "$2" "$tmp" && mv -f "$tmp" "$1" || { rm -f "$tmp"; exit 1; }`

var readScript = `[ -f "$1" ] || exit ` + strconv.Itoa(exitNoFile) + `; cat -- "$1"`

// Config names the host a Runner is bound to.
type Config struct {
	// Name is the host's name in hosts.yaml, used in messages.
	Name string
	// Address is the ssh destination.
	Address string
	// ConnectTimeout is ssh's ConnectTimeout; zero means ConnectTimeoutSeconds.
	ConnectTimeout time.Duration
	// ControlPath, when set, shares one ssh connection through this socket (RH-3).
	ControlPath string
}

// ControlPath is the control socket of host under the state dir.
func ControlPath(stateDir, host string) string {
	return filepath.Join(stateDir, socketDir, host+socketSuffix)
}

// Runner runs commands on one host through a base runner.
type Runner struct {
	base    runtime.Runner
	cfg     Config
	connect string
}

var _ runtime.Runner = (*Runner)(nil)

// New returns a Runner that runs on cfg.Address through base, which runs the local ssh process.
func New(base runtime.Runner, cfg Config) *Runner {
	connect := ConnectTimeoutSeconds
	if cfg.ConnectTimeout > 0 {
		connect = strconv.Itoa(max(1, int(cfg.ConnectTimeout/time.Second)))
	}
	return &Runner{base: base, cfg: cfg, connect: connect}
}

// Run runs cmd on the host. Dir becomes `cd <dir> &&`, Env becomes `env K=V`, Stdin is passed through. Exit 255 is an
// error wrapping ErrHostUnreachable, exit 127 one wrapping runtime.ErrProgramMissing; any other exit is the remote
// program's *runtime.ExitError, unchanged. A Cmd without Timeout gets runtime.GitLimit for git, else runtime.ToolTimeout.
func (r *Runner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) == 0 {
		return runtime.Result{}, runtime.ErrEmptyArgv
	}
	timeout := cmd.Timeout
	if timeout <= 0 {
		timeout = limit(cmd.Argv)
	}
	if r.cfg.ControlPath != "" {
		if err := os.MkdirAll(filepath.Dir(r.cfg.ControlPath), socketDirPerm); err != nil {
			return runtime.Result{}, fmt.Errorf("sshexec: host %s: make the control socket directory: %w; fix the state "+
				"directory or drop control_master in hosts.yaml", r.cfg.Name, err)
		}
	}
	res, err := r.base.Run(ctx, runtime.Cmd{Argv: r.argv(cmd), Timeout: timeout, Stdin: cmd.Stdin})
	var exit *runtime.ExitError
	switch {
	case !errors.As(err, &exit):
		return res, err
	case exit.Code == ExitConnect:
		return res, fmt.Errorf("%w: host %s (%s): ssh could not connect: %s; check the host's ssh access and address in hosts.yaml: %w",
			ErrHostUnreachable, r.cfg.Name, r.cfg.Address, exit.StderrTail, err)
	case exit.Code == exitMissing:
		return res, fmt.Errorf("%w: %s on host %s: %s; check the host's fanin_path and PATH: %w",
			runtime.ErrProgramMissing, cmd.Argv[0], r.cfg.Name, exit.StderrTail, err)
	}
	return res, err
}

// WriteFile writes data to path on the host with permission perm: into a sibling tmp file, then mv over path.
func (r *Runner) WriteFile(ctx context.Context, path string, data []byte, perm uint32) error {
	_, err := r.Run(ctx, runtime.Cmd{
		Argv:  []string{remoteShell, "-c", writeScript, remoteShell, path, fmt.Sprintf("%04o", perm&permMask)},
		Stdin: data,
	})
	if err != nil {
		return fmt.Errorf("sshexec: write %s on host %s: %w", path, r.cfg.Name, err)
	}
	return nil
}

// ReadFile returns the content of path on the host; ok is false when the file does not exist.
func (r *Runner) ReadFile(ctx context.Context, path string) (data []byte, ok bool, err error) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{remoteShell, "-c", readScript, remoteShell, path}})
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code == exitNoFile {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("sshexec: read %s on host %s: %w", path, r.cfg.Name, err)
	}
	return res.Stdout, true, nil
}

func (r *Runner) argv(cmd runtime.Cmd) []string {
	var line strings.Builder
	if cmd.Dir != "" {
		line.WriteString("cd " + Quote(cmd.Dir) + " && ")
	}
	words := cmd.Argv
	if len(cmd.Env) > 0 {
		words = append([]string{"env"}, append(append([]string{}, cmd.Env...), cmd.Argv...)...)
	}
	for i, w := range words {
		if i > 0 {
			line.WriteByte(' ')
		}
		line.WriteString(Quote(w))
	}
	argv := []string{Program, "-o", "BatchMode=yes", "-o", "ConnectTimeout=" + r.connect}
	if r.cfg.ControlPath != "" {
		argv = append(argv, "-o", "ControlMaster=auto", "-o", "ControlPath="+r.cfg.ControlPath,
			"-o", "ControlPersist="+ControlPersist)
	}
	return append(argv, r.cfg.Address, "--", line.String())
}

func limit(argv []string) time.Duration {
	if argv[0] == "git" {
		return runtime.GitLimit(argv[1:]...)
	}
	return runtime.ToolTimeout
}

// Quote returns s as one single-quoted word that sh, bash, zsh and fish read alike: a quote and a backslash are
// written outside the quotes, since fish also takes a backslash inside single quotes as an escape.
func Quote(s string) string { return "'" + quoteOut.Replace(s) + "'" }

// quoteOut closes the quote around each quote and backslash, writes it escaped and opens the quote again.
var quoteOut = strings.NewReplacer(`'`, `'\''`, `\`, `'\\'`)
