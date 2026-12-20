package hook

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
)

// The git program and the refs the pre-go check works on.
const (
	gitProgram = "git"
	remote     = "origin"
	// PreGoDir is the folder under the state directory that holds the throwaway worktrees.
	PreGoDir = "prego"
)

// The environment the pre-go check gets on top of fanind's.
const (
	EnvBase    = "FANIN_BASE"
	EnvBranch  = "FANIN_BRANCH"
	EnvBaseRef = "FANIN_BASE_REF"
)

// PreGoTimeout bounds the project's pre-go check unless the project sets pre_go_check_timeout.
const PreGoTimeout = 30 * time.Minute

// The remote pre-go check: the ssh program and options, the exit code ssh itself uses for a connection error, and the
// stdout line the check prints to name the head it checked.
const (
	sshProgram = sshexec.Program
	// SSHConnectTimeoutSeconds is ssh's ConnectTimeout in seconds.
	SSHConnectTimeoutSeconds = sshexec.ConnectTimeoutSeconds
	sshExitConnect           = sshexec.ExitConnect
	// HeadSeenPrefix leads the stdout line "FANIN_HEAD=<sha>" a remote check prints with the commit it checked.
	HeadSeenPrefix = "FANIN_HEAD="
	// tailLines is how many trailing output lines a failed check puts in its error.
	tailLines = 3
)

// PreGoOutputMax is the most runes of check output that go into the owner's question.
const PreGoOutputMax = 600

// ErrPreGoFailed matches a pre-go check that ran and failed; the PR is not ready for the go.
var ErrPreGoFailed = errors.New("hook: pre-go check failed")

// ErrPreGoUnreachable matches a remote pre-go check whose host ssh could not reach.
var ErrPreGoUnreachable = errors.New("hook: pre-go check host unreachable")

// ErrPreGoTimeout matches a remote pre-go check that ran past its timeout.
var ErrPreGoTimeout = errors.New("hook: pre-go check timed out")

// ErrPreGoStale matches a remote pre-go check that did not see the PR's head.
var ErrPreGoStale = errors.New("hook: pre-go check saw another head")

// PreGoRequest is one pre-go check of the PR from Branch into Base.
type PreGoRequest struct {
	Project string
	PR      int
	// Path is the project's checkout, where git fetches and adds the worktree.
	Path   string
	Base   string
	Branch string
	// Command is the project's pre_go_check; empty runs nothing.
	Command string
	// Dir is fanind's state directory; the worktree lives under Dir/PreGoDir.
	Dir string
	// Host is the ssh destination to run the check on; empty runs it locally in a throwaway worktree.
	Host string
	// Head is the PR head commit; a remote check gets it as its second argument and must have seen it.
	Head string
	// Timeout bounds the check; zero means PreGoTimeout.
	Timeout time.Duration
}

// PreGo runs pre-go checks through a runner.
type PreGo struct {
	r runtime.Runner
}

// NewPreGo returns a PreGo that runs git and the check through r.
func NewPreGo(r runtime.Runner) *PreGo { return &PreGo{r: r} }

// Run fetches Base and Branch, checks the branch out in a throwaway worktree, runs the check there and removes
// the worktree. It returns the trimmed output on exit 0; a failed check is an error wrapping ErrPreGoFailed (SCENARIOS
// GT-8, FP-6).
func (g *PreGo) Run(ctx context.Context, req PreGoRequest) (string, error) {
	if req.Command == "" {
		return "", nil
	}
	if err := req.validate(); err != nil {
		return "", err
	}
	if req.Host != "" {
		return g.runRemote(ctx, req)
	}
	if _, err := g.git(ctx, req, "fetch", "--quiet", remote, req.Base, req.Branch); err != nil {
		return "", fmt.Errorf("hook: pre-go check of project %q #%d: fetch %s and %s: %w", req.Project, req.PR,
			req.Base, req.Branch, err)
	}
	tree := filepath.Join(req.Dir, PreGoDir, req.Project+"-"+strconv.Itoa(req.PR))
	if _, err := g.git(ctx, req, "worktree", "add", "--force", "--detach", tree, "FETCH_HEAD"); err != nil {
		return "", fmt.Errorf("hook: pre-go check of project %q #%d: add worktree %s; remove it by hand if it is left over: %w",
			req.Project, req.PR, tree, err)
	}
	res, runErr := g.r.Run(ctx, runtime.Cmd{Argv: []string{Shell, ShellFlag, req.Command}, Dir: tree, Env: []string{
		EnvProject + "=" + req.Project, EnvPR + "=" + strconv.Itoa(req.PR), EnvBase + "=" + req.Base,
		EnvBranch + "=" + req.Branch, EnvBaseRef + "=" + remote + "/" + req.Base}, Timeout: req.timeout()})
	_, rmErr := g.git(context.WithoutCancel(ctx), req, "worktree", "remove", "--force", tree)
	if rmErr != nil {
		rmErr = fmt.Errorf("hook: pre-go check of project %q #%d: remove worktree %s: %w", req.Project, req.PR, tree,
			rmErr)
	}
	switch {
	case runErr != nil && ctx.Err() != nil:
		return "", errors.Join(fmt.Errorf("hook: pre-go check of project %q #%d cut off: %w", req.Project, req.PR,
			ctx.Err()), rmErr)
	case runErr != nil:
		return "", errors.Join(fmt.Errorf("%w: project %q #%d: %s; fix pre_go_check %q", ErrPreGoFailed, req.Project,
			req.PR, tail(res, runErr), req.Command), runErr, rmErr)
	case rmErr != nil:
		return "", rmErr
	}
	return clip(string(res.Stdout)), nil
}

// runRemote runs the check on req.Host over ssh with the branch and the head as arguments. Unreachable host, timeout
// and non-zero exit are three errors; a result for another head than req.Head is stale (SCENARIOS GT-13).
func (g *PreGo) runRemote(ctx context.Context, req PreGoRequest) (string, error) {
	line := req.Command + " " + shellQuote(req.Branch) + " " + shellQuote(req.Head)
	argv := []string{sshProgram, "-o", "BatchMode=yes", "-o", "ConnectTimeout=" + SSHConnectTimeoutSeconds, req.Host, line}
	res, err := g.r.Run(ctx, runtime.Cmd{Argv: argv, Timeout: req.timeout()})
	who := fmt.Sprintf("pre-go check of project %q #%d on host %s", req.Project, req.PR, req.Host)
	var exit *runtime.ExitError
	switch {
	case err != nil && ctx.Err() != nil:
		return "", fmt.Errorf("hook: %s cut off: %w", who, ctx.Err())
	case errors.Is(err, runtime.ErrTimeout):
		return "", fmt.Errorf("%w: %s ran past %s; speed the check up or raise pre_go_check_timeout: %w", ErrPreGoTimeout, who,
			req.timeout(), err)
	case errors.As(err, &exit) && exit.Code == sshExitConnect:
		return "", fmt.Errorf("%w: %s: ssh could not connect: %s; check pre_go_check_host and the host's ssh access: %w",
			ErrPreGoUnreachable, who, lastLines(exit.StderrTail), err)
	case errors.As(err, &exit):
		return "", fmt.Errorf("%w: %s failed with exit code %d: %s; fix pre_go_check %q: %w", ErrPreGoFailed, who, exit.Code,
			lastLines(exit.StderrTail, string(res.Stderr), string(res.Stdout)), req.Command, err)
	case err != nil:
		return "", fmt.Errorf("hook: %s: %w", who, err)
	}
	out, seen, ok := splitSeen(string(res.Stdout))
	if !ok || seen != req.Head {
		return "", fmt.Errorf("%w: %s saw head %q, the PR head is %s; the check must print %s<sha> of the commit it checked",
			ErrPreGoStale, who, seen, req.Head, HeadSeenPrefix)
	}
	return clip(out), nil
}

// splitSeen returns text without its head line and the head that line names.
func splitSeen(text string) (rest, seen string, ok bool) {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if sha, found := strings.CutPrefix(strings.TrimSpace(l), HeadSeenPrefix); found {
			seen, ok = sha, true
			continue
		}
		keep = append(keep, l)
	}
	return strings.Join(keep, "\n"), seen, ok
}

// lastLines returns the last tailLines non-empty lines of the first text that has any, joined with "; ".
func lastLines(texts ...string) string {
	for _, t := range texts {
		var lines []string
		for _, l := range strings.Split(t, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 {
			return strings.Join(lines[max(0, len(lines)-tailLines):], "; ")
		}
	}
	return "no output"
}

// shellQuote quotes s for a POSIX shell as one word.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (req PreGoRequest) timeout() time.Duration { return cmp.Or(req.Timeout, PreGoTimeout) }

func (g *PreGo) git(ctx context.Context, req PreGoRequest, args ...string) (runtime.Result, error) {
	return g.r.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", req.Path}, args...), Timeout: runtime.GitLimit(args...)})
}

func (req PreGoRequest) validate() error {
	switch {
	case req.Project == "":
		return fmt.Errorf("%w: no project; set PreGoRequest.Project", ErrInvalid)
	case req.PR <= 0:
		return fmt.Errorf("%w: PR %d of project %q; set PreGoRequest.PR", ErrInvalid, req.PR, req.Project)
	case req.Host != "" && (req.Head == "" || req.Branch == ""):
		return fmt.Errorf("%w: project %q has pre_go_check_host %q and needs the PR's Head and Branch; set them on PreGoRequest",
			ErrInvalid, req.Project, req.Host)
	case req.Host != "":
		return nil
	case req.Path == "" || req.Base == "" || req.Branch == "" || req.Dir == "":
		return fmt.Errorf("%w: project %q needs Path, Base, Branch and Dir; set them on PreGoRequest", ErrInvalid,
			req.Project)
	}
	return nil
}

// clip joins the non-empty lines of text with "; " and cuts the result at PreGoOutputMax runes.
func clip(text string) string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	out := strings.Join(lines, "; ")
	if r := []rune(out); len(r) > PreGoOutputMax {
		return string(r[:PreGoOutputMax]) + "…"
	}
	return out
}
