package guard

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const leaseOwn = "git push --force-with-lease origin " + ownBranch

// pushTool runs fanin_push's order check on r's worktree, whose project runs on host.
func (r orderRig) pushTool(t *testing.T, project, host string) error {
	t.Helper()
	p, ok := r.svc.d.Config.Current().Project(project)
	if !ok {
		t.Fatalf("no project %s", project)
	}
	p.Host = host
	return Order{Runner: r.git, Config: r.svc.d.Config}.PushTool(t.Context(), p, testRun, r.tree)
}

// TestBothPushesRefuseTheSameCommitsRH22 covers SCENARIOS RH-22 and GD-13 to GD-16: git push and fanin_push give the
// same verdict for the same history, on this host and on a worker host.
func TestBothPushesRefuseTheSameCommitsRH22(t *testing.T) {
	source := orderCommit{sourceSHA, []string{orderSource}}
	test := orderCommit{secondSHA, []string{orderTest}}
	badge := orderCommit{sourceSHA, []string{orderBadge}}
	tests := []struct {
		name    string
		commits []orderCommit
		project string
		set     func(orderRig)
		broken  bool
	}{
		{name: "source_first", commits: []orderCommit{source, test}, broken: true},
		{name: "test_and_source_in_one_commit", commits: []orderCommit{{sourceSHA, []string{orderSource, orderTest}}}, broken: true},
		{name: "test_first", commits: []orderCommit{test, source}},
		{name: "docs_only", commits: []orderCommit{{sourceSHA, []string{orderDocs}}}},
		{name: "no_commits"},
		{name: "review_skip_paths_only", commits: []orderCommit{badge}, set: func(r orderRig) {
			r.configure([]string{lowRiskPaths})
			r.git.out[r.filesKey()] = orderBadge + "\x00"
		}},
		{name: "proved_pure_move", commits: []orderCommit{source}, set: func(r orderRig) { r.pureMove() }},
		{name: "refused_trailer", commits: []orderCommit{source}, broken: true, set: func(r orderRig) {
			r.git.out[r.messagesKey()] = sourceSHA + "\nrefactor: x\n\nTest-First: none (pure refactor)\n\x00"
		}},
		{name: "forge_without_a_review", commits: []orderCommit{source}, project: giteaProject},
	}
	for _, tt := range tests {
		for _, host := range []string{config.HostLocal, testHost} {
			t.Run("RH-22_"+tt.name+"_on_"+host, func(t *testing.T) {
				r := newOrderRig(t, tt.commits...)
				if tt.set != nil {
					tt.set(r)
				}
				if tt.project != "" {
					r.runs.task.Project = tt.project
				}
				err := r.pushTool(t, r.runs.task.Project, host)
				ans := r.command(t, pushOwn)
				if errors.Is(err, ErrBrokenOrder) != tt.broken || (!tt.broken && err != nil) || ans.Deny != tt.broken {
					t.Fatalf("fanin_push = %v, git push = %+v; want both refused: %t", err, ans, tt.broken)
				}
				if !tt.broken {
					return
				}
				what, _, _ := strings.Cut(err.Error(), "proves from its diff")
				if !strings.Contains(what, sourceSHA[:12]) || !strings.Contains(what, orderSource) || !strings.Contains(ans.Reason, what) {
					t.Errorf("fanin_push says %q, git push %q; want the same commit, files and fix", err, ans.Reason)
				}
			})
		}
	}
}

// TestOrderRefusalNamesTheWayOnRH22 covers SCENARIOS RH-22 and GD-13: no refusal offers the other push as a way around.
func TestOrderRefusalNamesTheWayOnRH22(t *testing.T) {
	broken := orderCommit{sourceSHA, []string{orderSource}}
	t.Run("GD-13_git_push_says_fanin_push_refuses_the_commits_too", func(t *testing.T) {
		r := newOrderRig(t, broken)
		r.wantRefused(t, r.command(t, pushOwn), faninmcp.ToolPush+" refuses the same commits", leaseOwn)
	})
	t.Run("RH-22_a_local_run_gets_the_lease_push", func(t *testing.T) {
		err := newOrderRig(t, broken).pushTool(t, orderProject, config.HostLocal)
		if err == nil || !strings.HasSuffix(err.Error(), "\n"+leaseOwn) {
			t.Errorf("refusal = %v, want it to end with %q", err, leaseOwn)
		}
	})
	t.Run("RH-22_a_remote_run_is_never_sent_to_git_push", func(t *testing.T) {
		err := newOrderRig(t, broken).pushTool(t, orderProject, testHost)
		if err == nil || strings.Contains(err.Error(), "git push") || !strings.Contains(err.Error(), "needs_decision") {
			t.Errorf("refusal = %v, want the blocked report for a pushed commit and no git push", err)
		}
	})
}

// TestPushToolOrderUnreadableRH22 covers SCENARIOS RH-22 and GD-15: an order that cannot be computed refuses.
func TestPushToolOrderUnreadableRH22(t *testing.T) {
	gone := fmt.Errorf("%w: ssh could not connect", sshexec.ErrHostUnreachable)
	for name, set := range map[string]func(orderRig){
		"head":    func(r orderRig) { r.git.errs[keyVerifyHead] = gone },
		"history": func(r orderRig) { r.git.errs[r.logKey()] = gone },
		"branch":  func(r orderRig) { r.git.errs["branch --show-current"] = gone },
	} {
		t.Run("RH-22_unreachable_"+name, func(t *testing.T) {
			r := newOrderRig(t, orderCommit{sourceSHA, []string{orderSource}})
			set(r)
			err := r.pushTool(t, orderProject, config.HostLocal)
			if !errors.Is(err, sshexec.ErrHostUnreachable) || errors.Is(err, ErrBrokenOrder) ||
				!strings.Contains(err.Error(), "cannot check the test-first order") {
				t.Errorf("PushTool = %v, want an error naming the unreachable host and no verdict", err)
			}
		})
	}
	t.Run("RH-22_a_forge_that_is_not_configured", func(t *testing.T) {
		r := newOrderRig(t)
		if err := r.pushTool(t, testProject, testHost); err == nil || !strings.Contains(err.Error(), `forge "gone"`) {
			t.Errorf("PushTool = %v, want an error naming the forge", err)
		}
	})
}
