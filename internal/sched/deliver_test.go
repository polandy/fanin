package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	pushProj   = "alpha"
	pushRunBr  = "feat/875-push"
	pushToken  = "run-secret"
	pushPRURL  = "https://github.com/acme/alpha/pull/12"
	pushBaseBr = "develop"
	pushSHA    = "c0ffee"
	pushWhy    = "why"
	pushOther  = "feat/other"
	pushTree   = "/srv/worktrees/alpha-t1"
)

// fakePushRuns answers every token check with a run on branch, or err.
type fakePushRuns struct {
	branch string
	err    error
}

func (f fakePushRuns) Current(context.Context, model.RunID, string) (model.Run, model.Task, error) {
	return model.Run{ID: "r1", TaskID: "t1", Branch: f.branch}, model.Task{ID: "t1", Project: pushProj}, f.err
}

// fakeDeliverer records each delivery and answers res or err.
type fakeDeliverer struct {
	res faninmcp.PushAnswer
	err error
	got []PushRequest
}

func (f *fakeDeliverer) Deliver(_ context.Context, req PushRequest) (faninmcp.PushAnswer, error) {
	f.got = append(f.got, req)
	return f.res, f.err
}

func newPusher(t *testing.T, runs PushRuns, d Deliverer) *Pusher {
	t.Helper()
	deps := PusherDeps{Runs: runs, Config: config.Config{Projects: []config.Project{
		{Name: pushProj, Base: pushBaseBr}}}, Deliverer: d}
	if f, ok := runs.(fakePushRuns); ok {
		deps.Heads = &fakeHeads{branch: f.branch}
	}
	p, err := NewPusher(pusherDeps(t, deps))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// pusherDeps fills the collaborators a case does not set with a readable worktree and an empty store.
func pusherDeps(t *testing.T, d PusherDeps) PusherDeps {
	t.Helper()
	if d.Guard == nil {
		d.Guard = &fakeGuard{}
	}
	if d.Worktree == nil {
		d.Worktree = fixedTree(pushTree, true, nil)
	}
	if d.Heads == nil {
		d.Heads = &fakeHeads{branch: pushRunBr}
	}
	if d.HostHeads == nil {
		d.HostHeads = func(string) (PushHeads, error) { return &fakeHeads{branch: pushRunBr}, nil }
	}
	if d.Store == nil {
		d.Store = openStore(t)
	}
	return d
}

func fixedTree(path string, ok bool, err error) func(context.Context, config.Project, model.Task, string) (string, bool, error) {
	return func(context.Context, config.Project, model.Task, string) (string, bool, error) { return path, ok, err }
}

// fakeHeads answers the checked-out branch and commit of pushTree and records each branch read.
type fakeHeads struct {
	sha    string
	branch string
	err    error
	got    []string
}

func (f *fakeHeads) Head(_ context.Context, tree string) (string, error) {
	f.got = append(f.got, tree)
	return f.branch, f.err
}

func (f *fakeHeads) HeadCommit(context.Context, string) (string, error) { return f.sha, f.err }

func okDeliverer() *fakeDeliverer {
	return &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, PR: 12, URL: pushPRURL, Opened: true}}
}

func TestRH37PushHandsTheRunBranchToTheDeliverer(t *testing.T) {
	d := okDeliverer()
	got, err := newPusher(t, fakePushRuns{branch: pushRunBr}, d).Push(t.Context(), "r1", pushToken,
		faninmcp.Push{Branch: pushRunBr, Title: "feat: x", Body: pushWhy})
	if err != nil {
		t.Fatalf("RH-37: Push = %v", err)
	}
	if d := cmp.Diff(okDeliverer().res, got); d != "" {
		t.Errorf("RH-37: answer (-want +got):\n%s", d)
	}
	want := []PushRequest{{Project: config.Project{Name: pushProj, Base: pushBaseBr},
		Task: model.Task{ID: "t1", Project: pushProj}, Run: model.Run{ID: "r1", TaskID: "t1", Branch: pushRunBr},
		Branch: pushRunBr, Title: "feat: x", Body: pushWhy}}
	if diff := cmp.Diff(want, d.got); diff != "" {
		t.Errorf("RH-37: delivery (-want +got):\n%s", diff)
	}
}

// see SCENARIOS SC-57
func TestSC57PushAnswerCarriesTheGuardsNote(t *testing.T) {
	const note = "outside allowed_paths: README.md"
	p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Deliverer: okDeliverer(),
		Guard: &fakeGuard{note: note}, Heads: &fakeHeads{branch: pushRunBr, sha: pushSHA},
		Config: config.Config{Projects: []config.Project{{Name: pushProj, Base: pushBaseBr}}}}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
	if err != nil || got.Note != note || got.PR != okDeliverer().res.PR || !strings.HasSuffix(got.Text(), "\n"+note) {
		t.Errorf("Push = %+v, %v; want PR %d with the note", got, err, okDeliverer().res.PR)
	}
}

// fakeGuard records the worktree of each check and answers err.
type fakeGuard struct {
	err  error
	note string
	got  []string
}

func (f *fakeGuard) Check(_ context.Context, _ config.Project, _ model.RunID, _, tree string) (string, error) {
	f.got = append(f.got, tree)
	return f.note, f.err
}

// see SCENARIOS RH-22
func TestRH22PushRunsTheGuardTierFirst(t *testing.T) {
	refusal := fmt.Errorf("%w: verify fail at step test", faninmcp.ErrPushRefused)
	broken := errors.New("store is locked")
	cases := []struct {
		name       string
		guard      error
		noTree     bool
		refused    bool
		mention    string
		checked    []string
		deliveries int
	}{
		{name: "guard_passes", checked: []string{pushTree}, deliveries: 1},
		{name: "guard_refuses", guard: refusal, refused: true, mention: "verify fail at step test", checked: []string{pushTree}},
		{name: "guard_fails", guard: broken, refused: true, mention: broken.Error(), checked: []string{pushTree}},
		{name: "run_without_a_tree", noTree: true, refused: true, mention: "no worktree"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, g := okDeliverer(), &fakeGuard{err: tc.guard}
			deps := PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Deliverer: d, Guard: g,
				Config: config.Config{Projects: []config.Project{{Name: pushProj, Base: pushBaseBr}}}}
			if tc.noTree {
				deps.Worktree = fixedTree("", false, nil)
			}
			p, err := NewPusher(pusherDeps(t, deps))
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
			if tc.refused != errors.Is(err, faninmcp.ErrPushRefused) || (!tc.refused && err != nil) {
				t.Fatalf("RH-22: Push = %v, want refused %t", err, tc.refused)
			}
			if tc.refused && !strings.Contains(err.Error(), tc.mention) {
				t.Errorf("RH-22: message %q does not name %q", err, tc.mention)
			}
			if diff := cmp.Diff(tc.checked, g.got); diff != "" {
				t.Errorf("RH-22: guard checks (-want +got):\n%s", diff)
			}
			if len(d.got) != tc.deliveries {
				t.Errorf("RH-22: %d deliveries, want %d", len(d.got), tc.deliveries)
			}
		})
	}
}

// movingGuard runs move while the tier "runs".
type movingGuard struct{ move func() }

func (g movingGuard) Check(context.Context, config.Project, model.RunID, string, string) (string, error) {
	g.move()
	return "", nil
}

// see SCENARIOS RH-22: the checked worktree has the delivered branch checked out, before and after the tier.
func TestRH22PushChecksTheCommitItDelivers(t *testing.T) {
	const host = "box"
	cases := []struct {
		name    string
		host    string
		heads   fakeHeads
		hostErr error
		move    func(*fakeHeads)
		mention string
	}{
		{name: "local_branch_checked_out", heads: fakeHeads{branch: pushRunBr, sha: pushSHA}},
		{name: "remote_branch_checked_out", host: host, heads: fakeHeads{branch: pushRunBr, sha: pushSHA}},
		{name: "another_branch", heads: fakeHeads{branch: pushOther}, mention: pushOther},
		{name: "another_branch_on_the_host", host: host, heads: fakeHeads{branch: pushOther}, mention: pushOther},
		{name: "detached_head", heads: fakeHeads{err: errors.New("not a symbolic ref")}, mention: "not a symbolic ref"},
		{name: "unknown_host", host: host, hostErr: errors.New("no such host"), mention: "no such host"},
		{name: "commit_during_the_tier", heads: fakeHeads{branch: pushRunBr, sha: pushSHA},
			move: func(h *fakeHeads) { h.sha = "beef" }, mention: "moved"},
		{name: "switched_during_the_tier", heads: fakeHeads{branch: pushRunBr, sha: pushSHA},
			move: func(h *fakeHeads) { h.branch = pushOther }, mention: pushOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, heads := okDeliverer(), tc.heads
			deps := PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Deliverer: d,
				Guard: movingGuard{func() {
					if tc.move != nil {
						tc.move(&heads)
					}
				}},
				Config: config.Config{Projects: []config.Project{{Name: pushProj, Base: pushBaseBr, Host: tc.host}}}}
			// The worktree of a remote project is read on its host only.
			other := &fakeHeads{branch: "read-on-the-wrong-host"}
			if tc.host == "" {
				deps.Heads = &heads
				deps.HostHeads = func(string) (PushHeads, error) { return other, nil }
			} else {
				deps.Heads = other
				deps.HostHeads = func(name string) (PushHeads, error) {
					if name != host {
						t.Errorf("RH-22: host %q, want %q", name, host)
					}
					return &heads, tc.hostErr
				}
			}
			p, err := NewPusher(pusherDeps(t, deps))
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
			if tc.mention == "" {
				if err != nil || len(d.got) != 1 {
					t.Fatalf("RH-22: Push = %v (%d deliveries), want one delivery", err, len(d.got))
				}
				return
			}
			if !errors.Is(err, faninmcp.ErrPushRefused) || !strings.Contains(err.Error(), tc.mention) || len(d.got) != 0 {
				t.Errorf("RH-22: Push = %v (%d deliveries), want faninmcp.ErrPushRefused naming %q and none", err,
					len(d.got), tc.mention)
			}
		})
	}
}

func TestRH35PushChecksTheRunTokenFirst(t *testing.T) {
	for name, runErr := range map[string]error{
		"wrong_token": report.ErrToken,
		"stale_run":   report.ErrStaleRun,
	} {
		t.Run(name, func(t *testing.T) {
			d := okDeliverer()
			_, err := newPusher(t, fakePushRuns{branch: pushRunBr, err: runErr}, d).Push(t.Context(), "r1", "bad",
				faninmcp.Push{Branch: pushRunBr})
			if !errors.Is(err, runErr) {
				t.Errorf("RH-35: Push = %v, want %v", err, runErr)
			}
			if len(d.got) != 0 {
				t.Errorf("RH-35: Deliverer called %d times, want none", len(d.got))
			}
		})
	}
}

// see SCENARIOS RH-24, RH-36
func TestRH36PushRefusesEveryBranchButTheRunsOwn(t *testing.T) {
	cases := []struct {
		name, runBranch, branch string
		want                    []string
	}{
		{"other_branch", pushRunBr, pushOther, []string{pushOther, pushRunBr, "name your own branch"}},
		{"forced_refspec", pushRunBr, "+" + pushRunBr, []string{"+" + pushRunBr, pushRunBr}},
		{"refspec_to_main", pushRunBr, pushRunBr + ":main", []string{pushRunBr + ":main"}},
		{"full_ref", pushRunBr, "refs/heads/" + pushRunBr, []string{"refs/heads/" + pushRunBr}},
		{"empty", pushRunBr, "", []string{`""`, pushRunBr}},
		{"run_on_the_base", pushBaseBr, pushBaseBr, []string{pushBaseBr, "project's base", "a branch of its own"}},
		{"run_on_main", baseMain, baseMain, []string{`"main"`, "protected"}},
		{"run_on_master", "master", "master", []string{`"master"`, "protected"}},
		{"run_without_branch", "", "", []string{"no branch"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := okDeliverer()
			_, err := newPusher(t, fakePushRuns{branch: tc.runBranch}, d).Push(t.Context(), "r1", pushToken,
				faninmcp.Push{Branch: tc.branch})
			if !errors.Is(err, faninmcp.ErrPushRefused) {
				t.Fatalf("RH-36: Push(%q) = %v, want faninmcp.ErrPushRefused", tc.branch, err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("RH-36: message %q does not name %q", err, w)
				}
			}
			if len(d.got) != 0 {
				t.Errorf("RH-36: Deliverer called %d times, want none", len(d.got))
			}
		})
	}
	t.Run("unknown_project", func(t *testing.T) {
		d := okDeliverer()
		p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Config: config.Config{}, Deliverer: d}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr}); !errors.Is(err, faninmcp.ErrPushRefused) || len(d.got) != 0 {
			t.Errorf("RH-36: Push of an unconfigured project = %v (%d deliveries), want faninmcp.ErrPushRefused and none", err, len(d.got))
		}
	})
}

// branchlessStore holds task t1 with run r1, which has no branch yet.
func branchlessStore(t *testing.T) *store.Store {
	t.Helper()
	st := openStore(t)
	seedTask(t, st, model.Task{ID: "t1", Project: pushProj, Title: "local push", Shape: model.ShapePR, State: model.TaskRunning})
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1, State: model.RunWorking})
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

func storedBranch(t *testing.T, st *store.Store) string {
	t.Helper()
	run, err := st.Run(t.Context(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	return run.Branch
}

func TestRH36PushRegistersTheWorktreeBranchOfALocalRun(t *testing.T) {
	for name, host := range map[string]string{"no_host": "", "local_host": config.HostLocal} {
		t.Run(name, func(t *testing.T) {
			st, d, heads := branchlessStore(t), okDeliverer(), &fakeHeads{branch: pushRunBr}
			p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: fakePushRuns{}, Config: config.Config{
				Projects: []config.Project{{Name: pushProj, Base: pushBaseBr, Host: host}}},
				Deliverer: d, Heads: heads, Store: st}))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr}); err != nil {
				t.Fatalf("RH-36: Push = %v", err)
			}
			if len(d.got) != 1 || d.got[0].Branch != pushRunBr || d.got[0].Run.Branch != pushRunBr {
				t.Errorf("RH-36: deliveries %+v, want one of %s", d.got, pushRunBr)
			}
			if got := storedBranch(t, st); got != pushRunBr {
				t.Errorf("RH-36: stored branch %q, want %q", got, pushRunBr)
			}
			if diff := cmp.Diff([]string{pushTree, pushTree, pushTree}, heads.got); diff != "" {
				t.Errorf("RH-36: worktrees read (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRH36PushNeverRegistersABranchOnTheWorkersWordAlone(t *testing.T) {
	detached := errors.New("fatal: ref HEAD is not a symbolic ref")
	gone := errors.New("fatal: cannot change to the worktree")
	broken := errors.New("store: disk gone")
	fallback := []string{"git push", "done_pr"}
	cases := []struct {
		name   string
		branch string
		head   fakeHeads
		host   string
		tree   func(context.Context, config.Project, model.Task, string) (string, bool, error)
		want   []string
		cause  error
	}{
		{name: "other_branch", branch: pushRunBr, head: fakeHeads{branch: pushOther},
			want: append([]string{pushOther, pushRunBr}, fallback...)},
		{name: "detached_head", branch: pushRunBr, head: fakeHeads{err: detached},
			want: append([]string{pushRunBr, "detached"}, fallback...), cause: detached},
		{name: "unreadable_worktree", branch: pushRunBr, head: fakeHeads{err: gone},
			want: append([]string{pushRunBr, pushTree}, fallback...), cause: gone},
		{name: "run_without_worktree", branch: pushRunBr, head: fakeHeads{branch: pushRunBr}, tree: fixedTree("", false, nil),
			want: append([]string{pushRunBr}, fallback...)},
		{name: "worktree_lookup_fails", branch: pushRunBr, head: fakeHeads{branch: pushRunBr},
			tree: fixedTree("", false, broken), want: append([]string{pushRunBr}, fallback...), cause: broken},
		{name: "on_the_base", branch: pushBaseBr, head: fakeHeads{branch: pushBaseBr}, want: []string{"project's base"}},
		{name: "on_main", branch: baseMain, head: fakeHeads{branch: baseMain}, want: []string{"protected"}},
		{name: "on_master", branch: "master", head: fakeHeads{branch: "master"}, want: []string{"protected"}},
		{name: "remote_run", branch: pushRunBr, head: fakeHeads{branch: pushRunBr}, host: "builder",
			want: []string{"no branch"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, d := branchlessStore(t), okDeliverer()
			p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: fakePushRuns{}, Config: config.Config{
				Projects: []config.Project{{Name: pushProj, Base: pushBaseBr, Host: tc.host}}},
				Deliverer: d, Heads: &tc.head, Worktree: tc.tree, Store: st}))
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: tc.branch})
			if !errors.Is(err, faninmcp.ErrPushRefused) {
				t.Fatalf("RH-36: Push(%q) = %v, want faninmcp.ErrPushRefused", tc.branch, err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("RH-36: %v does not wrap %v", err, tc.cause)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("RH-36: message %q does not name %q", err, w)
				}
			}
			if len(d.got) != 0 {
				t.Errorf("RH-36: Deliverer called %d times, want none", len(d.got))
			}
			if got := storedBranch(t, st); got != "" {
				t.Errorf("RH-36: stored branch %q, want none", got)
			}
		})
	}
	t.Run("store_fails", func(t *testing.T) {
		d := okDeliverer()
		// The empty store knows no run r1, so storing its branch fails.
		p := newPusher(t, fakePushRuns{}, d)
		p.d.Heads = &fakeHeads{branch: pushRunBr}
		_, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
		if !errors.Is(err, store.ErrNotFound) || len(d.got) != 0 {
			t.Errorf("RH-36: Push = %v (%d deliveries), want store.ErrNotFound and none", err, len(d.got))
		}
	})
}

func TestRH37DelivererErrorIsNeverSuccess(t *testing.T) {
	cause := errors.New("non-fast-forward")
	cases := []struct {
		name string
		d    Deliverer
	}{
		{"deliverer_error", &fakeDeliverer{res: okDeliverer().res, err: cause}},
		{"answer_without_pr", &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, URL: pushPRURL}}},
		{"answer_without_url", &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, PR: 12}}},
		{"no_deliverer", NoDeliverer{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newPusher(t, fakePushRuns{branch: pushRunBr}, tc.d).Push(t.Context(), "r1", pushToken,
				faninmcp.Push{Branch: pushRunBr})
			if !errors.Is(err, faninmcp.ErrPushNotDelivered) || got != (faninmcp.PushAnswer{}) {
				t.Errorf("RH-37: Push = %+v, %v; want faninmcp.ErrPushNotDelivered and no answer", got, err)
			}
			if err != nil && !strings.Contains(err.Error(), pushRunBr) {
				t.Errorf("RH-37: message %q does not name the branch", err)
			}
		})
	}
	t.Run("cause_stays_in_the_chain", func(t *testing.T) {
		_, err := newPusher(t, fakePushRuns{branch: pushRunBr}, &fakeDeliverer{err: cause}).Push(t.Context(), "r1",
			pushToken, faninmcp.Push{Branch: pushRunBr})
		if !errors.Is(err, cause) {
			t.Errorf("RH-37: Push = %v, want the Deliverer's cause in the chain", err)
		}
	})
}

func TestNewPusherNeedsEveryDep(t *testing.T) {
	for name, unset := range map[string]func(*PusherDeps){
		"no_runs":      func(d *PusherDeps) { d.Runs = nil },
		"no_config":    func(d *PusherDeps) { d.Config = nil },
		"no_deliverer": func(d *PusherDeps) { d.Deliverer = nil },
		"no_worktree":  func(d *PusherDeps) { d.Worktree = nil },
		"no_heads":     func(d *PusherDeps) { d.Heads = nil },
		"no_hostheads": func(d *PusherDeps) { d.HostHeads = nil },
		"no_store":     func(d *PusherDeps) { d.Store = nil },
		"no_guard":     func(d *PusherDeps) { d.Guard = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := pusherDeps(t, PusherDeps{Runs: fakePushRuns{}, Config: config.Config{}, Deliverer: NoDeliverer{}})
			unset(&d)
			if _, err := NewPusher(d); !errors.Is(err, ErrPusherDeps) {
				t.Errorf("NewPusher = %v, want ErrPusherDeps", err)
			}
		})
	}
}

func TestRH21PushToolNameIsTheMCPTool(t *testing.T) {
	if PushToolName != faninmcp.ToolPush || !strings.Contains(RemotePromptNote, "branch") {
		t.Errorf("RH-21: PushToolName %q, note %q; want %q with the branch argument", PushToolName, RemotePromptNote,
			faninmcp.ToolPush)
	}
}

// see SCENARIOS RH-24
func TestRH24PusherKeepsTheDelivererRefusal(t *testing.T) {
	cause := fmt.Errorf("%w: branch %q is protected on the forge", faninmcp.ErrPushRefused, pushRunBr)
	_, err := newPusher(t, fakePushRuns{branch: pushRunBr}, &fakeDeliverer{err: cause}).Push(t.Context(), "r1",
		pushToken, faninmcp.Push{Branch: pushRunBr})
	if !errors.Is(err, faninmcp.ErrPushRefused) || errors.Is(err, faninmcp.ErrPushNotDelivered) {
		t.Errorf("Push = %v, want a refusal (403), not a failed delivery", err)
	}
}
