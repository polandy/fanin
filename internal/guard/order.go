package guard

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// checkOrder denies a push of the task branch whose test-first order is broken without its proved pure moves, and one
// whose order cannot be computed (SCENARIOS GD-13 to GD-16).
func (s *Service) checkOrder(ctx context.Context, p config.Project, task model.Task, run model.RunID, tree string,
	pushes []gitCall, log *slog.Logger) (faninmcp.HookAnswer, bool) {
	refuse := func(err error) (faninmcp.HookAnswer, bool) {
		log.WarnContext(ctx, "guard: cannot check the test-first order, push denied", "err", err)
		return denyAnswer(fmt.Sprintf("fanin: push denied, cannot check the test-first order (%v); fix that and push again",
			err)), true
	}
	if ok, err := s.reportsOrder(p); err != nil {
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
		head, err := s.git(ctx, tree, "rev-parse", "--verify", "--end-of-options", src+"^{commit}")
		if err != nil {
			return refuse(err)
		}
		broken, err := review.PushOrder(ctx, s.d.Runner, review.Request{Project: p.Name, TaskID: task.ID, RunID: run,
			Dir: tree, Head: strings.TrimSpace(head)}, p.Base, p.ReviewSkipPaths)
		if err != nil {
			return refuse(err)
		}
		if broken != nil {
			log.WarnContext(ctx, "guard: push denied, test-first order broken", "commit", broken.Commit)
			note := ""
			if broken.Note != "" {
				note = "\nIts Test-First trailer does not count: " + broken.Note
			}
			return denyAnswer(fmt.Sprintf("fanin: push denied, the test-first order is broken: commit %s changes source "+
				"before any test-only commit; its files: %s%s\nFix: put the failing tests in a commit of their own before it; "+
				"only a commit that is a pure move needs none, with the line `Test-First: none (pure move)` in its own "+
				"message, which fanind proves from its diff; "+
				"a rewrite of your own task branch is pushed with --force-with-lease, as a command of its own after the "+
				"rewrite:\n%s", broken.Commit, broken.FileList(), note, leaseCommand(own))), true
		}
	}
	return faninmcp.HookAnswer{}, false
}

// reportsOrder reports whether fanind's review states the test-first order for p: it reviews GitHub projects only.
func (s *Service) reportsOrder(p config.Project) (bool, error) {
	if p.Forge == "" {
		return false, nil
	}
	f, ok := s.d.Config.Current().Forges[p.Forge]
	if !ok {
		return false, fmt.Errorf("guard: forge %q of project %s is not configured; add it to forges.yaml", p.Forge, p.Name)
	}
	return f.Kind == config.ForgeGitHub, nil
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
