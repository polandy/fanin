package guard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ErrBrokenOrder is a push whose test-first order is broken; the text names the commit, its files and the fix.
var ErrBrokenOrder = errors.New("the test-first order is broken")

// Order is the test-first order check that the git push hook and fanin_push share (SCENARIOS GD-13 to GD-16, RH-22).
type Order struct {
	// Runner runs git where the worktree is.
	Runner runtime.Runner
	Config config.Source
}

// PushTool refuses a fanin_push of tree's head for p: ErrBrokenOrder with the way on for a run on p's host, or the
// cause of an order that cannot be computed.
func (o Order) PushTool(ctx context.Context, p config.Project, run model.RunID, tree string) error {
	states, err := o.states(p)
	if err == nil && states {
		err = o.check(ctx, p, review.Request{Project: p.Name, RunID: run, Dir: tree}, refHead)
	}
	switch {
	case err == nil:
		return nil
	case !errors.Is(err, ErrBrokenOrder):
		return fmt.Errorf(orderUnreadable, err)
	case isRemote(p):
		return fmt.Errorf("%w; rewrite the commits that are not pushed yet. %s never rewrites a pushed commit: when "+
			"the commit is already pushed, report blocked with reason needs_decision", err, faninmcp.ToolPush)
	}
	own, readErr := gitIn(ctx, o.Runner, tree, "branch", "--show-current")
	if readErr != nil {
		return fmt.Errorf(orderUnreadable, readErr)
	}
	return fmt.Errorf("%w; when the branch is already pushed, push the rewrite with --force-with-lease first, as a "+
		"command of its own after the rewrite:\n%s", err, leaseCommand(strings.TrimSpace(own)))
}

// orderUnreadable wraps the cause of an order that cannot be computed.
const orderUnreadable = "cannot check the test-first order: %w"

// check is ErrBrokenOrder when the commits up to src in req.Dir break the order without the proved pure moves, any
// other error when that cannot be told.
func (o Order) check(ctx context.Context, p config.Project, req review.Request, src string) error {
	head, err := gitIn(ctx, o.Runner, req.Dir, "rev-parse", "--verify", "--end-of-options", src+"^{commit}")
	if err != nil {
		return err
	}
	req.Head = strings.TrimSpace(head)
	broken, err := review.PushOrder(ctx, o.Runner, req, p.Base, p.ReviewSkipPaths)
	if err != nil || broken == nil {
		return err
	}
	note := ""
	if broken.Note != "" {
		note = "\nIts Test-First trailer does not count: " + broken.Note
	}
	return fmt.Errorf("%w: commit %s changes source before any test-only commit; its files: %s%s\nFix: put the failing "+
		"tests in a commit of their own before it; only a commit that is a pure move needs none, with the line "+
		"`Test-First: none (pure move)` in its own message, which fanind proves from its diff", ErrBrokenOrder,
		broken.Commit, broken.FileList(), note)
}

// states reports whether fanind's review states the test-first order for p: it reviews GitHub projects only.
func (o Order) states(p config.Project) (bool, error) {
	if p.Forge == "" {
		return false, nil
	}
	f, ok := o.Config.Current().Forges[p.Forge]
	if !ok {
		return false, fmt.Errorf("guard: forge %q of project %s is not configured; add it to forges.yaml", p.Forge, p.Name)
	}
	return f.Kind == config.ForgeGitHub, nil
}

// checkOrder denies a push of the task branch whose test-first order is broken without its proved pure moves, and one
// whose order cannot be computed (SCENARIOS GD-13 to GD-16).
func (s *Service) checkOrder(ctx context.Context, p config.Project, task model.Task, run model.RunID, tree string,
	pushes []gitCall, log *slog.Logger) (faninmcp.HookAnswer, bool) {
	refuse := func(err error) (faninmcp.HookAnswer, bool) {
		log.WarnContext(ctx, "guard: cannot check the test-first order, push denied", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: push denied, cannot check the test-first order (%v); fix that and push again",
			err)), true
	}
	o := Order{Runner: s.d.Runner, Config: s.d.Config}
	if ok, err := o.states(p); err != nil {
		return refuse(err)
	} else if !ok {
		return faninmcp.HookAnswer{}, false
	}
	own, err := s.ownBranch(ctx, task, tree)
	if err != nil {
		return refuse(err)
	}
	for _, c := range pushes {
		src := c.pushSource(own)
		if src == "" {
			continue
		}
		err := o.check(ctx, p, review.Request{Project: p.Name, TaskID: task.ID, RunID: run, Dir: tree}, src)
		switch {
		case errors.Is(err, ErrBrokenOrder):
			log.WarnContext(ctx, "guard: push denied, test-first order broken", "err", err)
			return denyAnswer(fmt.Sprintf("fanin: push denied, %v; %s refuses the same commits. A rewrite of your own task "+
				"branch is pushed with --force-with-lease, as a command of its own after the rewrite:\n%s", err,
				faninmcp.ToolPush, leaseCommand(own))), true
		case err != nil:
			return refuse(err)
		}
	}
	return faninmcp.HookAnswer{}, false
}

// pushSource is the revision a push call sends to the branch own, HEAD when it names no refspec or one the shell
// expands; "" when it sends none to own, as with --tags alone.
func (c gitCall) pushSource(own string) string {
	if c.has("--delete", "-d") {
		return ""
	}
	if i := slices.IndexFunc(c.args, func(a string) bool { return strings.ContainsAny(a, "<>") }); i >= 0 {
		c.args = c.args[:i] // a redirect is no refspec
	}
	var specs []string
	for _, a := range c.args {
		if !strings.HasPrefix(a, "-") {
			specs = append(specs, strings.TrimPrefix(a, "+"))
		}
	}
	if len(specs) < 2 {
		if c.has(flagTags) {
			return "" // git sends the tags alone
		}
		return refHead
	}
	for i, dst := range c.pushTargets(own) {
		src, _, _ := strings.Cut(specs[i+1], ":")
		switch {
		case strings.ContainsAny(specs[i+1], "$`"):
			return refHead
		case strings.TrimPrefix(dst, "+") == own:
			return src
		}
	}
	return ""
}
