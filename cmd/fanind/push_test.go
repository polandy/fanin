package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	pushAddr    = "fanin@example.org"
	pushUnknown = "nope"
)

// see SCENARIOS RH-23
func TestRH23PushHostsAreTheSSHHostsOfHostsYAML(t *testing.T) {
	cfg := config.Config{Hosts: map[string]config.Host{
		hostBox:          {Name: hostBox, Address: pushAddr},
		config.HostLocal: {Name: config.HostLocal, Local: true},
	}}
	remote := testutil.NewRecordingRunner(t)
	hosts := pushHosts(cfg, remote)
	h, err := hosts(hostBox)
	if err != nil {
		t.Fatalf("host box: %v", err)
	}
	if h.Name != hostBox || h.Address != pushAddr || h.SSHCommand != "ssh -o BatchMode=yes -o ConnectTimeout=15" || h.Runner == nil {
		t.Errorf("host = %+v, want box at %s with the ssh runner's command", h, pushAddr)
	}
	for _, name := range []string{"gone", config.HostLocal} {
		if _, err := hosts(name); !errors.Is(err, errNoPushHost) {
			t.Errorf("host %q: err = %v, want errNoPushHost", name, err)
		}
	}
	if calls := remote.Calls(); len(calls) != 0 {
		t.Errorf("resolving hosts ran %q, want nothing", calls)
	}
}

// see SCENARIOS RH-25
func TestRH25PushDeliveryUsesTheProjectsForge(t *testing.T) {
	f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	d := pushDelivery(cfg, nil, f)
	var _ sched.Deliverer = d
	p := betaOf(t, cfg)
	if _, err := d.Forge(t.Context(), p); err != nil {
		t.Errorf("forge of %s: %v", p.Name, err)
	}
	if _, err := d.Forge(t.Context(), config.Project{Name: pushUnknown}); err == nil {
		t.Error("forge of an unknown project: want an error")
	}
	want := forge.PRURL(forge.Kind(cfg.Forges[p.Forge].Kind), cfg.Forges[p.Forge].URL, ghRepo, ghPRNumber)
	if got := d.PRURL(p, ghRepo, ghPRNumber); got != want || got == "" {
		t.Errorf("PRURL = %q, want %q", got, want)
	}
	if got := d.Mirror(p); got != "" {
		t.Errorf("Mirror without a mirror directory = %q, want empty", got)
	}
}

// see SCENARIOS RH-37
func TestRH37PushWithoutForgesFailsClosed(t *testing.T) {
	if d := pushDeliverer(config.Config{}, nil, nil); d != (sched.NoDeliverer{}) {
		t.Errorf("deliverer without forges = %T, want sched.NoDeliverer", d)
	}
	f, cfg, _, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pushDeliverer(cfg, nil, f).(sched.BranchDelivery); !ok {
		t.Error("deliverer with forges: want sched.BranchDelivery")
	}
}

// fakePushVerify counts its runs and answers res or err.
type fakePushVerify struct {
	res   faninmcp.VerifyResult
	err   error
	calls int
	hint  string
}

func (f *fakePushVerify) OwnerHint(context.Context, model.RunID, string) string { return f.hint }

func (f *fakePushVerify) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	f.calls++
	return f.res, f.err
}

// see SCENARIOS RH-22
func TestRH22PushGuard(t *testing.T) {
	const tree, hintNote, goHint = "/srv/worktrees/alpha-t1", "outside allowed_paths: README.md", "Makefile needs the go"
	pass := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	notGreen := func(o faninmcp.Outcome, step string) faninmcp.VerifyResult {
		return faninmcp.VerifyResult{Outcome: o, Step: step, Detail: "why " + string(o)}
	}
	cases := []struct {
		name     string
		host     string
		merge    error
		verify   fakePushVerify
		refused  bool
		mention  string
		note     string
		verified int
	}{
		{name: "pass", verify: fakePushVerify{res: pass}, verified: 1},
		{name: "SC-57_files_outside_a_hint", verify: fakePushVerify{res: faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass,
			Note: hintNote}}, note: hintNote, verified: 1},
		{name: "SC-57_files_outside_a_hint_without_steps", verify: fakePushVerify{res: faninmcp.VerifyResult{Note: hintNote},
			err: verify.ErrNotConfigured}, note: hintNote, verified: 1},
		{name: "GD-17_files_that_need_the_go", verify: fakePushVerify{res: pass, hint: goHint}, note: goHint, verified: 1},
		{name: "GD-17_both_notes_without_steps", verify: fakePushVerify{res: faninmcp.VerifyResult{Note: hintNote}, hint: goHint,
			err: verify.ErrNotConfigured}, note: hintNote + "\n" + goHint, verified: 1},
		{name: "fail", verify: fakePushVerify{res: notGreen(faninmcp.OutcomeFail, "test")}, refused: true,
			mention: "verify fail at step test", verified: 1},
		{name: "timeout", verify: fakePushVerify{res: notGreen(faninmcp.OutcomeTimeout, "test")}, refused: true,
			mention: "verify timeout at step test", verified: 1},
		{name: "busy", verify: fakePushVerify{res: notGreen(faninmcp.OutcomeBusy, "test")}, refused: true,
			mention: "verify busy at step test", verified: 1},
		{name: "no_steps_configured", verify: fakePushVerify{err: verify.ErrNotConfigured}, verified: 1},
		{name: "no_steps_but_a_path_outside_the_scope", verify: fakePushVerify{res: notGreen(faninmcp.OutcomeFail, "scope")},
			refused: true, mention: "at step scope", verified: 1},
		{name: "no_worktree", verify: fakePushVerify{err: verify.ErrNoWorktree}, refused: true,
			mention: verify.ErrNoWorktree.Error(), verified: 1},
		{name: "verify_cannot_run", verify: fakePushVerify{err: errors.New("sh: not found")}, refused: true,
			mention: "sh: not found", verified: 1},
		{name: "bad_merge", merge: &runtime.ExitError{Code: 1, StderrTail: "conflict marker in a.go"}, refused: true,
			mention: "conflict marker in a.go"},
		{name: "remote_project", host: hostBox, merge: &runtime.ExitError{Code: 1, StderrTail: "conflict marker in a.go"},
			refused: true, mention: "conflict marker in a.go"},
		{name: "remote_project_clean_merge", host: hostBox, verify: fakePushVerify{res: pass}, verified: 1},
		{name: "remote_host_unreachable", host: hostBox, merge: sshexec.ErrHostUnreachable, refused: true,
			mention: sshexec.ErrHostUnreachable.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			r.Expect(mergecheck.Argv(tree, mergecheck.All, "HEAD"), testutil.Reply{Err: tc.merge})
			v := tc.verify
			note, err := pushGuard{runner: r, verify: &v}.Check(t.Context(), config.Project{Name: project, Host: tc.host}, "r1",
				"run-secret", tree)
			r.Done()
			if tc.refused != errors.Is(err, faninmcp.ErrPushRefused) || (!tc.refused && err != nil) {
				t.Fatalf("RH-22: Check = %v, want refused %t", err, tc.refused)
			}
			if tc.refused && (!strings.Contains(err.Error(), tc.mention) ||
				!strings.HasSuffix(err.Error(), "fix it and call fanin_push again")) {
				t.Errorf("RH-22: message %q, want it to name %q and end with the way on", err, tc.mention)
			}
			if note != tc.note {
				t.Errorf("SC-57: note = %q, want %q", note, tc.note)
			}
			if v.calls != tc.verified {
				t.Errorf("RH-22: verify ran %d times, want %d", v.calls, tc.verified)
			}
		})
	}
}

// orderGit answers the history log and passes every other command, or fails them all with err.
type orderGit struct {
	log string
	err error
}

func (g orderGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	args := strings.Join(cmd.Argv, " ")
	switch {
	case g.err != nil:
		return runtime.Result{}, g.err
	case strings.Contains(args, "--name-only --format="):
		return runtime.Result{Stdout: []byte(g.log)}, nil
	case strings.Contains(args, "--name-only -z"):
		return runtime.Result{Stdout: []byte("Makefile\x00")}, nil
	}
	return runtime.Result{}, nil
}

// see SCENARIOS RH-22
func TestRH22PushGuardChecksTheTestFirstOrder(t *testing.T) {
	const (
		sourceFirst = "\x1eaaaaaaaaaaaaaaaa\n\nMakefile\n\x1ebbbbbbbbbbbbbbbb\n\ntests/t.sh\n"
		testFirst   = "\x1ebbbbbbbbbbbbbbbb\n\ntests/t.sh\n\x1eaaaaaaaaaaaaaaaa\n\nMakefile\n"
		gh          = "gh"
	)
	cfg := config.Config{Forges: map[string]config.Forge{gh: {Kind: config.ForgeGitHub}}}
	for _, tc := range []struct {
		name    string
		git     orderGit
		skip    []string
		mention string
	}{
		{name: "broken_order", git: orderGit{log: sourceFirst}, mention: "commit aaaaaaaaaaaa changes source"},
		{name: "host_unreachable", git: orderGit{err: sshexec.ErrHostUnreachable}, mention: "cannot check the test-first order"},
		{name: "exempt_change", git: orderGit{log: sourceFirst}, skip: []string{"Makefile"}},
		{name: "correct_order", git: orderGit{log: testFirst}},
	} {
		for _, host := range []string{config.HostLocal, hostBox} {
			t.Run(tc.name+"_on_"+host, func(t *testing.T) {
				v := fakePushVerify{res: faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}}
				p := config.Project{Name: project, Host: host, Forge: gh, Base: baseBranch, ReviewSkipPaths: tc.skip}
				_, err := pushGuard{live: cfg, runner: tc.git, verify: &v}.Check(t.Context(), p, "r1", "run-secret", "/srv/worktrees/alpha-t1")
				if tc.mention == "" {
					if err != nil || v.calls != 1 {
						t.Fatalf("RH-22: Check = %v after %d verify runs, want a pass after one", err, v.calls)
					}
					return
				}
				if !errors.Is(err, faninmcp.ErrPushRefused) || v.calls != 0 {
					t.Fatalf("RH-22: Check = %v after %d verify runs, want a refusal before the tier", err, v.calls)
				}
				if !strings.Contains(err.Error(), tc.mention) || !strings.HasSuffix(err.Error(), pushAgain) {
					t.Errorf("RH-22: message %q, want it to name %q and end with the way on", err, tc.mention)
				}
			})
		}
	}
}

// see SCENARIOS RH-22
func TestRH22PushHeadsReadTheWorktreeOnItsHost(t *testing.T) {
	cfg := config.Config{Hosts: map[string]config.Host{hostBox: {Name: hostBox, Address: pushAddr}}}
	heads := pushHeads(cfg, testutil.NewRecordingRunner(t))
	h, err := heads(hostBox)
	if err != nil {
		t.Fatalf("host box: %v", err)
	}
	if g, ok := h.(sched.GitBranchWork); !ok || g.Runner == nil {
		t.Errorf("heads = %T, want sched.GitBranchWork with the host's runner", h)
	}
	if _, err := heads("gone"); !errors.Is(err, errNoPushHost) {
		t.Errorf("unknown host: err = %v, want errNoPushHost", err)
	}
}
