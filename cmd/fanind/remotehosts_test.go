package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/triage"
)

const (
	hgHost     = "build1"
	hgRemote   = "gamma"
	hgLocal    = "local1"
	hgClone    = "/srv/src/gamma"
	hgTree     = "/srv/src/gamma-7-x"
	hgMirror   = "/state/mirrors/build1/gamma.git"
	hgBranch   = "feat/7-x"
	hgLocalDir = "/work/local1"
	hgQuiet    = "--quiet"
	hgTodo     = "TODO.md"
	hgSkill    = "create-verify-skill"
)

var errHG = errors.New("no such host")

func hgConfig() config.Config {
	return config.Config{
		Hosts: map[string]config.Host{hgHost: {Name: hgHost, Address: "w@example.org", FaninPath: "/opt/fanin",
			Workdir: "/srv/fanin", TunnelPort: 7421}},
		Projects: []config.Project{
			{Name: hgRemote, Path: hgClone, Base: baseBranch, Host: hgHost, Loop: config.LoopFanin},
			{Name: hgLocal, Path: hgLocalDir, Base: baseBranch, Host: config.HostLocal, Loop: config.LoopFanin,
				WorktreeDir: "/work/trees"},
			{Name: "bash", Path: "/srv/src/other", Host: hgHost, Loop: config.LoopBash},
		},
	}
}

// hgOwner knows the one run worktree hgTree, of a task on hgHost.
func hgOwner(_ context.Context, dir string) (config.Project, bool, error) {
	return hgConfig().Projects[0], dir == hgTree, nil
}

// hgFeed records the branches it is asked to feed.
type hgFeed struct {
	fed []string
	err error
}

func (f *hgFeed) Feed(_ context.Context, p config.Project, base string, branches ...string) error {
	f.fed = append(f.fed, strings.Join(append([]string{p.Name, base}, branches...), " "))
	return f.err
}

type hgRig struct {
	hostGit
	control, host *testutil.RecordingRunner
	feed          *hgFeed
}

func newHGRig(t *testing.T) hgRig {
	t.Helper()
	r := hgRig{control: testutil.NewRecordingRunner(t), host: testutil.NewRecordingRunner(t), feed: &hgFeed{}}
	r.hostGit = hostGit{local: r.control, live: hgConfig(), owner: hgOwner,
		hosts: func(name string) (runtime.Runner, error) {
			if name != hgHost {
				return nil, errHG
			}
			return r.host, nil
		},
		delivery: sched.BranchDelivery{Local: r.control, Feed: r.feed,
			Mirror: func(config.Project) string { return hgMirror },
			Host: func(string) (mirror.Host, error) {
				return mirror.Host{Name: hgHost, Address: "w@example.org", Runner: r.host, SSHCommand: "ssh"}, nil
			}}}
	t.Cleanup(r.control.Done)
	t.Cleanup(r.host.Done)
	return r
}

func gitIn(dir string, args ...string) runtime.Cmd {
	return runtime.Cmd{Argv: append([]string{gitProgram, "-C", dir}, args...), Timeout: runtime.GitTimeout}
}

// see SCENARIOS RH-39
func TestRH39HostGitRunsWhereTheWorktreeIs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cmd    runtime.Cmd
		onHost bool
	}{
		{"worktree", gitIn(hgTree, "status"), true},
		{"by_dir", runtime.Cmd{Argv: []string{gitProgram, "status"}, Dir: hgTree}, true},
		{"merge_check", runtime.Cmd{Argv: []string{"bash", "-c", "true", "check-merge", "all", hgTree, "HEAD"}}, true},
		{"local_project", gitIn("/work/trees/local1-3-y", "status"), false},
		{"bash_project_on_the_host", gitIn("/srv/src/other", "status"), false},
		{"no_directory", runtime.Cmd{Argv: []string{gitProgram, "version"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newHGRig(t)
			want := r.control
			if tc.onHost {
				want = r.host
			}
			tc.cmd.Timeout = runtime.GitTimeout
			want.Expect(tc.cmd.Argv, testutil.Reply{Stdout: "ok"})
			if res, err := r.Run(t.Context(), tc.cmd); err != nil || string(res.Stdout) != "ok" {
				t.Errorf("Run = %q, %v; want the scripted answer", res.Stdout, err)
			}
		})
	}
	t.Run("the_caller_names_the_host_of_a_call_in_the_clone", func(t *testing.T) {
		for name, onHost := range map[string]bool{hgHost: true, config.HostLocal: false} {
			r := newHGRig(t)
			want := r.control
			if onHost {
				want = r.host
			}
			cmd := gitIn(hgClone, "worktree", "list")
			want.Expect(cmd.Argv, testutil.Reply{Stdout: "ok"})
			p := hgConfig().Projects[0]
			p.Host = name
			if res, err := r.On(p).Run(t.Context(), cmd); err != nil || string(res.Stdout) != "ok" {
				t.Errorf("Run on %s = %q, %v; want the scripted answer", name, res.Stdout, err)
			}
		}
	})
	t.Run("a_path_of_a_remote_project_without_a_host_runs_nowhere", func(t *testing.T) {
		for _, dir := range []string{hgClone, hgClone + "/docs", hgClone + "-9-gone"} {
			if _, err := newHGRig(t).Run(t.Context(), gitIn(dir, "status")); !errors.Is(err, sched.ErrTreeHost) {
				t.Errorf("git in %s = %v, want ErrTreeHost", dir, err)
			}
		}
	})
	t.Run("an_unreadable_owner_runs_nowhere", func(t *testing.T) {
		r := newHGRig(t)
		r.owner = func(context.Context, string) (config.Project, bool, error) { return config.Project{}, false, errHG }
		if _, err := r.Run(t.Context(), gitIn(hgTree, "status")); !errors.Is(err, errHG) {
			t.Errorf("git = %v, want the owner's error", err)
		}
	})
	t.Run("unknown_host_is_an_error", func(t *testing.T) {
		r := newHGRig(t)
		r.hosts = func(string) (runtime.Runner, error) { return nil, errHG }
		for _, args := range [][]string{{"status"}, {gitFetch, mirrorRemote}} {
			if _, err := r.Run(t.Context(), gitIn(hgTree, args...)); !errors.Is(err, errHG) {
				t.Errorf("git %v = %v, want the host's error", args, err)
			}
		}
	})
}

// see SCENARIOS RH-39
func TestRH39HostGitReachesOriginThroughTheMirror(t *testing.T) {
	t.Run(gitPush, func(t *testing.T) {
		r := newHGRig(t)
		ref := sched.RemoteRefPrefix + hgBranch
		r.control.Expect([]string{gitProgram, "-C", hgMirror, gitFetch, "-q", "w@example.org:" + hgTree, "+HEAD:" + ref},
			testutil.Reply{})
		r.control.Expect([]string{gitProgram, "-C", hgMirror, "rev-list", "--objects", "--filter=blob:limit=1024",
			"--filter=object:type=blob", ref, "--not", "--remotes=origin"}, testutil.Reply{})
		r.control.Expect([]string{gitProgram, "-C", hgMirror, gitPush, "-q", mirrorRemote, ref + ":refs/heads/" + hgBranch}, testutil.Reply{})
		if _, err := r.Run(t.Context(), gitIn(hgTree, gitPush, "--no-verify", mirrorRemote, "HEAD:refs/heads/"+hgBranch)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{"gamma main " + hgBranch}, r.feed.fed); diff != "" {
			t.Errorf("fed (-want +got):\n%s", diff)
		}
	})
	t.Run("another_push_is_refused", func(t *testing.T) {
		for _, args := range [][]string{{gitPush}, {gitPush, mirrorRemote, "x"}, {gitPush, mirrorRemote, ":refs/heads/x"},
			{gitPush, mirrorRemote, "+HEAD:refs/heads/x"}, {gitPush, forceFlag, mirrorRemote, "HEAD:refs/heads/x"}} {
			if _, err := newHGRig(t).Run(t.Context(), gitIn(hgTree, args...)); !errors.Is(err, errHostGit) {
				t.Errorf("git %q = %v, want errHostGit", args, err)
			}
		}
	})
	t.Run("fetch_named_branches", func(t *testing.T) {
		r := newHGRig(t)
		for _, args := range [][]string{{gitFetch, mirrorRemote, baseBranch, hgBranch}, {gitFetch, "-q", mirrorRemote, baseBranch}} {
			if _, err := r.Run(t.Context(), gitIn(hgTree, args...)); err != nil {
				t.Fatal(err)
			}
		}
		if diff := cmp.Diff([]string{"gamma main " + hgBranch, "gamma main"}, r.feed.fed); diff != "" {
			t.Errorf("fed (-want +got):\n%s", diff)
		}
	})
	t.Run("plain_fetch_feeds_the_worktrees_branch", func(t *testing.T) {
		r := newHGRig(t)
		head := []string{gitProgram, "-C", hgTree, "symbolic-ref", "--short", "HEAD"}
		r.host.Expect(head, testutil.Reply{Stdout: hgBranch + "\n"})
		if _, err := r.Run(t.Context(), gitIn(hgTree, gitFetch, mirrorRemote)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{"gamma main " + hgBranch}, r.feed.fed); diff != "" {
			t.Errorf("fed (-want +got):\n%s", diff)
		}
		r.host.Expect(head, testutil.Reply{ExitCode: 128})
		if _, err := r.Run(t.Context(), gitIn(hgTree, gitFetch, mirrorRemote)); err == nil || len(r.feed.fed) != 1 {
			t.Errorf("fetch of a detached worktree = %v, fed %v; want an error and no feed", err, r.feed.fed)
		}
	})
	t.Run("no_feed_is_an_error", func(t *testing.T) {
		r := newHGRig(t)
		r.delivery.Feed = nil
		if _, err := r.Run(t.Context(), gitIn(hgTree, gitFetch, mirrorRemote, baseBranch)); !errors.Is(err, sched.ErrNoBaseFeed) {
			t.Errorf("fetch = %v, want ErrNoBaseFeed", err)
		}
	})
	t.Run("ls_remote_and_prune_ask_the_mirror", func(t *testing.T) {
		r := newHGRig(t)
		for _, args := range [][]string{{gitLsRemote, mirrorRemote, "refs/heads/x"}, {gitRemote, "prune", mirrorRemote}} {
			r.control.Expect(append([]string{gitProgram, "-C", hgMirror}, args...), testutil.Reply{})
			if _, err := r.Run(t.Context(), gitIn(hgTree, args...)); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// see SCENARIOS SC-49
func TestBranchFilesOfAHolderOnAWorkerHostSC49(t *testing.T) {
	const baseRef, branchRef = "refs/heads/" + baseBranch, "refs/heads/" + hgBranch
	argv := func(dir string, args ...string) []string { return gitIn(dir, args...).Argv }
	diff := func(dir, from, to string) []string {
		return argv(dir, "diff", "--name-only", "--no-renames", "-z", from+"..."+to, "--")
	}
	atRest := func(r hgRig) {
		r.host.Expect(argv(hgTree, "symbolic-ref", "--short", "HEAD"), testutil.Reply{Stdout: hgBranch + "\n"})
		for _, ref := range []string{"MERGE_HEAD", "REBASE_HEAD"} {
			r.host.Expect(argv(hgTree, "rev-parse", "-q", "--verify", ref), testutil.Reply{Err: &runtime.ExitError{Code: 1}})
		}
	}
	read := func(r hgRig) ([]string, error) {
		diff, err := sched.GitBranchWork{Runner: r.hostGit}.BranchFiles(t.Context(), hgConfig().Projects[0], hgTree, hgBranch)
		return diff.Files, err
	}
	for _, tc := range []struct {
		name, heads string
		fetched     []string
		pushed      bool
		want        []string
	}{
		{"SC-49_the_mirrors_diff_joins_the_hosts", "b0\t" + baseRef + "\nc1\t" + branchRef + "\n",
			[]string{baseRef, branchRef}, true, []string{"ahead.go", "both.go", "local.go"}},
		{"SC-49_a_branch_never_pushed_is_read_on_the_host", "b0\t" + baseRef + "\n", []string{baseRef}, false,
			[]string{"both.go", "local.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newHGRig(t)
			atRest(r)
			r.control.Expect(argv(hgMirror, gitLsRemote, mirrorRemote, baseRef, branchRef), testutil.Reply{Stdout: tc.heads})
			r.control.Expect(argv(hgMirror, append([]string{gitFetch, "-q", "--no-tags", "--no-write-fetch-head", "--refmap=",
				mirrorRemote}, tc.fetched...)...), testutil.Reply{})
			r.host.Expect(diff(hgTree, "refs/remotes/origin/"+baseBranch, branchRef), testutil.Reply{Stdout: "both.go\x00local.go\x00"})
			if tc.pushed {
				r.control.Expect(diff(hgMirror, "b0", "c1"), testutil.Reply{Stdout: "ahead.go\x00both.go\x00"})
			}
			got, err := read(r)
			if d := cmp.Diff(tc.want, got); err != nil || d != "" {
				t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
			}
			if len(r.feed.fed) != 0 {
				t.Errorf("fed %v, want no feed: it moves the refs of the host's clone", r.feed.fed)
			}
		})
	}
	t.Run("SC-49_a_project_without_a_mirror_is_unreadable", func(t *testing.T) {
		r := newHGRig(t)
		r.delivery.Mirror = func(config.Project) string { return "" }
		atRest(r)
		if got, err := read(r); !errors.Is(err, errNoMirrorDir) {
			t.Errorf("BranchFiles = %q, %v; want errNoMirrorDir", got, err)
		}
	})
	t.Run("SC-49_an_owner_unreadable_from_the_origin_on_is_unreadable", func(t *testing.T) {
		r, asked := newHGRig(t), 0
		r.owner = func(ctx context.Context, dir string) (config.Project, bool, error) {
			if asked++; asked > 3 {
				return config.Project{}, false, errHG
			}
			return hgOwner(ctx, dir)
		}
		atRest(r)
		if got, err := read(r); !errors.Is(err, errHG) {
			t.Errorf("BranchFiles = %q, %v; want the owner's error", got, err)
		}
	})
	t.Run("SC-49_a_worktree_here_reads_its_own_origin", func(t *testing.T) {
		const tree = "/work/trees/local1-3-y"
		r := newHGRig(t)
		r.control.Expect(argv(tree, "symbolic-ref", "--short", "HEAD"), testutil.Reply{Stdout: hgBranch + "\n"})
		for _, ref := range []string{"MERGE_HEAD", "REBASE_HEAD"} {
			r.control.Expect(argv(tree, "rev-parse", "-q", "--verify", ref), testutil.Reply{Err: &runtime.ExitError{Code: 1}})
		}
		r.control.Expect(argv(tree, gitLsRemote, mirrorRemote, baseRef, branchRef), testutil.Reply{Err: errHG})
		got, err := sched.GitBranchWork{Runner: r.hostGit}.BranchFiles(t.Context(), hgConfig().Projects[1], tree, hgBranch)
		if !errors.Is(err, errHG) {
			t.Errorf("BranchFiles = %q, %v; want the error of the worktree's own origin", got, err)
		}
	})
}

func hgForges(t *testing.T) (*forges, *testutil.RecordingRunner) {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	return &forges{runner: r, mirrorDir: func(config.Project) string { return hgMirror }}, r
}

// see SCENARIOS RH-38
func TestRH38ControlSideOfARemoteProjectIsTheMirror(t *testing.T) {
	remote, local := hgConfig().Projects[0], hgConfig().Projects[1]
	fg, _ := hgForges(t)
	got, err := fg.control(remote)
	if err != nil || got.Path != hgMirror || got.Host != config.HostLocal || got.WorktreeDir != "" {
		t.Errorf("control(remote) = %+v, %v; want the mirror on the control host", got, err)
	}
	if got, err := fg.control(local); err != nil || got.Path != local.Path || got.WorktreeDir != local.WorktreeDir {
		t.Errorf("control(local) = %+v, %v; want the project itself", got, err)
	}
	if fg.treeRunner() != fg.runner {
		t.Error("treeRunner without a routed runner is not the plain one")
	}

	none := &forges{runner: fg.runner}
	calls := map[string]func() error{
		"control":         func() error { _, err := none.control(remote); return err },
		"base_files":      func() error { _, err := none.BaseFiles(t.Context(), remote); return err },
		"fresh_base":      func() error { _, err := freshClashes{none}.BaseFiles(t.Context(), remote); return err },
		"review_worktree": func() error { return hostTrees{forges: none}.RemoveDetached(t.Context(), remote, hgMirror+"-r") },
		"review": func() error {
			_, err := (&reviews{forges: none}).Review(t.Context(), remote, model.Run{}, 7, "", "")
			return err
		},
		"facts": func() error { _, _, err := (&reviews{forges: none}).Facts(t.Context(), remote, 7); return err },
		"clear": func() error { return (&reviews{forges: none}).Clear(t.Context(), remote, 7) },
		"arbiter": func() error {
			_, err := (&arbiters{dirs: controlDirs{live: hgConfig(), bases: newBaseTrees(none, none.runner, slog.New(slog.DiscardHandler))}}).Rule(t.Context(), remote, model.Run{}, arbiter.Input{})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name+"_without_a_mirror_fails", func(t *testing.T) {
			if err := call(); !errors.Is(err, errNoMirror) {
				t.Errorf("err = %v, want errNoMirror", err)
			}
		})
	}
}

// dirProbe is every headless kind; it records the directory it is given and the todo file it reads there.
type dirProbe struct {
	sched.Picker
	sched.Planner
	sched.Triager
	sched.PreGoCheck
	dirs, todos []string
	base        string
}

func (d *dirProbe) read(dir string) {
	d.dirs = append(d.dirs, dir)
	if data, err := os.ReadFile(filepath.Join(dir, hgTodo)); err == nil {
		d.todos = append(d.todos, string(data))
	}
}

func (d *dirProbe) Pick(_ context.Context, r pick.Request) (pick.Result, error) {
	d.read(r.Dir)
	return pick.Result{}, nil
}

func (d *dirProbe) Plan(_ context.Context, r plan.Request) (plan.Result, error) {
	d.read(r.Dir)
	d.base = r.Base
	return plan.Result{}, nil
}

func (d *dirProbe) Triage(_ context.Context, r triage.Request) (triage.Result, error) {
	d.read(r.Dir)
	return triage.Result{}, nil
}

func (d *dirProbe) Run(_ context.Context, r hook.PreGoRequest) (string, error) {
	d.dirs = append(d.dirs, r.Path)
	return "", nil
}

// treeGit is git on the control host: a worktree add writes the todo file into the tree; fail names a subcommand that fails.
type treeGit struct {
	calls []string
	fail  string
}

func (g *treeGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	args := cmd.Argv[3:]
	g.calls = append(g.calls, strings.Join(args[:min(2, len(args))], " "))
	if g.fail != "" && strings.HasPrefix(strings.Join(args, " "), g.fail) {
		return runtime.Result{}, errHG
	}
	if args[0] == "worktree" && args[1] == "add" {
		return runtime.Result{}, os.WriteFile(filepath.Join(args[len(args)-2], hgTodo), []byte(args[len(args)-1]), 0o600)
	}
	return runtime.Result{}, nil
}

// hgBases are the base checkouts of a mirror in a temp directory.
func hgBases(t *testing.T, g *treeGit) (controlDirs, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "gamma.git")
	fg := &forges{runner: g, mirrorDir: func(config.Project) string { return dir }}
	return controlDirs{live: hgConfig(), bases: newBaseTrees(fg, g, slog.New(slog.DiscardHandler))}, dir
}

// runHeadless runs every headless kind on project and returns what they saw.
func runHeadless(t *testing.T, c controlDirs, project, dir string) (*dirProbe, []error) {
	t.Helper()
	probe := &dirProbe{}
	_, e1 := controlPicker{Picker: probe, dirs: c}.Pick(t.Context(), pick.Request{Project: project, Dir: dir})
	_, e2 := controlPlanner{Planner: probe, dirs: c}.Plan(t.Context(), plan.Request{Project: project, Dir: dir, Base: baseBranch})
	_, e3 := controlTriager{Triager: probe, dirs: c}.Triage(t.Context(), triage.Request{Project: project, Dir: dir})
	_, e4 := controlPreGo{PreGoCheck: probe, dirs: c}.Run(t.Context(), hook.PreGoRequest{Project: project, Path: dir})
	return probe, []error{e1, e2, e3, e4}
}

// see SCENARIOS RH-38
func TestRH38HeadlessKindsReadABaseCheckout(t *testing.T) {
	g := &treeGit{}
	c, mirrorDir := hgBases(t, g)
	stale := filepath.Join(mirrorDir, baseTreeDir, "run-old")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	probe, errs := runHeadless(t, c, hgRemote, hgClone)
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	ref := "refs/remotes/origin/" + baseBranch
	if diff := cmp.Diff([]string{ref, ref, ref}, probe.todos); diff != "" {
		t.Errorf("todo files read (-want +got):\n%s", diff)
	}
	if probe.dirs[3] != mirrorDir || probe.base != "origin/"+baseBranch {
		t.Errorf("pre-go in %s, plan base %q; want the mirror and origin's base", probe.dirs[3], probe.base)
	}
	if n := slices.Index(g.calls, "worktree add"); n < 1 || g.calls[n-1] != "fetch "+hgQuiet {
		t.Errorf("git calls %q, want a fetch right before each checkout", g.calls)
	}
	if left, err := os.ReadDir(filepath.Join(mirrorDir, baseTreeDir)); err != nil || len(left) != 0 {
		t.Errorf("checkouts left = %v, %v; want none, also not the one of an earlier fanind", left, err)
	}

	local, errs := runHeadless(t, c, hgLocal, hgLocalDir)
	if diff := cmp.Diff([]string{hgLocalDir, hgLocalDir, hgLocalDir, hgLocalDir}, local.dirs); diff != "" || errors.Join(errs...) != nil {
		t.Errorf("local project (-want +got):\n%s errs %v", diff, errs)
	}
	if local.base != baseBranch {
		t.Errorf("local plan base = %q, want %q", local.base, baseBranch)
	}
}

// see SCENARIOS RH-38
func TestRH38HeadlessKindsFailWithoutABaseCheckout(t *testing.T) {
	for _, fail := range []string{gitFetch, "worktree add"} {
		t.Run(fail, func(t *testing.T) {
			c, mirrorDir := hgBases(t, &treeGit{fail: fail})
			probe, errs := runHeadless(t, c, hgRemote, hgClone)
			for i, err := range errs[:3] {
				if !errors.Is(err, errHG) {
					t.Errorf("kind %d = %v, want the git error", i, err)
				}
			}
			if len(probe.dirs) != 1 {
				t.Errorf("kinds ran in %q, want only the pre-go check in the mirror", probe.dirs)
			}
			if left, err := filepath.Glob(filepath.Join(mirrorDir, baseTreeDir, "*")); err != nil || len(left) != 0 {
				t.Errorf("checkouts left = %q, %v; want none", left, err)
			}
		})
	}
	t.Run("stale_checkout_stays", func(t *testing.T) {
		c, mirrorDir := hgBases(t, &treeGit{fail: "worktree list"})
		if err := os.MkdirAll(filepath.Join(mirrorDir, baseTreeDir, "run-old"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, errs := runHeadless(t, c, hgRemote, hgClone); !errors.Is(errs[0], errHG) {
			t.Errorf("Pick = %v, want the failed cleanup", errs[0])
		}
	})
	t.Run("cleanup_fails_after_the_run", func(t *testing.T) {
		c, _ := hgBases(t, &treeGit{fail: "worktree list"})
		probe, errs := runHeadless(t, c, hgRemote, hgClone)
		if err := errors.Join(errs...); err != nil || len(probe.todos) != 3 {
			t.Errorf("errs %v, todos %q; want the answers kept", err, probe.todos)
		}
	})
	t.Run("unwritable_mirror", func(t *testing.T) {
		c, mirrorDir := hgBases(t, &treeGit{})
		if err := os.WriteFile(mirrorDir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, errs := runHeadless(t, c, hgRemote, hgClone); errs[0] == nil {
			t.Error("Pick without a mirror directory passed")
		}
	})
	t.Run("no_mirror", func(t *testing.T) {
		c := controlDirs{live: hgConfig(), bases: newBaseTrees(&forges{}, &treeGit{}, slog.New(slog.DiscardHandler))}
		probe, errs := runHeadless(t, c, hgRemote, hgClone)
		for i, err := range errs {
			if !errors.Is(err, errNoMirror) || len(probe.dirs) != 0 {
				t.Errorf("kind %d = %v in %q, want errNoMirror before the call", i, err, probe.dirs)
			}
		}
	})
}

// see SCENARIOS RH-38
func TestRH38ScopeReadsTheMirrorsBase(t *testing.T) {
	r := testutil.NewRecordingRunner(t)
	defer r.Done()
	b := baseTree{runner: r, dir: hgMirror, ref: "refs/remotes/origin/main"}
	ls := func(name, out string) {
		r.Expect([]string{gitProgram, "-C", hgMirror, gitLsTree, b.ref, "--", name}, testutil.Reply{Stdout: out})
	}
	ls("docs/a.md", "100644 blob 1\tdocs/a.md\n")
	r.Expect([]string{gitProgram, "-C", hgMirror, "show", b.ref + ":docs/a.md"}, testutil.Reply{Stdout: "A"})
	if data, err := b.Read(t.Context(), "docs/a.md"); err != nil || string(data) != "A" {
		t.Errorf("Read = %q, %v; want A", data, err)
	}
	ls("docs/", "100644 blob 1\tdocs/a.md\n040000 tree 2\tdocs/sub\n100644 blob 3\tdocs/b.md\n")
	if names, err := b.List(t.Context(), "docs"); err != nil || !slices.Equal(names, []string{"a.md", "b.md"}) {
		t.Errorf("List = %q, %v; want the two files", names, err)
	}
	ls("none", "")
	if _, err := b.Read(t.Context(), "none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read of a missing file = %v, want fs.ErrNotExist", err)
	}
	r.Expect([]string{gitProgram, "-C", hgMirror, gitLsTree, b.ref, "--", "x/"}, testutil.Reply{ExitCode: 128})
	if _, err := b.List(t.Context(), "x"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("List on an unreadable mirror = %v, want an error that is no missing file", err)
	}
}

// see SCENARIOS RH-38
func TestRH38TrackedFilesOfARemoteProjectComeFromTheMirror(t *testing.T) {
	fg, r := hgForges(t)
	local := func(context.Context, config.Project) ([]string, error) { return []string{"local"}, nil }
	r.Expect([]string{gitProgram, "-C", hgMirror, gitLsTree, "-r", nameOnlyFlag, "origin/main"}, testutil.Reply{Stdout: "a\nb\n"})
	if got, err := trackedFiles(fg, local)(t.Context(), hgConfig().Projects[0]); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("remote = %q, %v; want the mirror's files", got, err)
	}
	for name, f := range map[string]*forges{"local_project": fg, "no_forges": nil} {
		if got, err := trackedFiles(f, local)(t.Context(), hgConfig().Projects[1]); err != nil || !slices.Equal(got, []string{"local"}) {
			t.Errorf("%s = %q, %v; want the checkout's files", name, got, err)
		}
	}
}

// see SCENARIOS RH-9
func TestRH9RemoteHostsAreWiredWithAWarning(t *testing.T) {
	cfg, logs := hgConfig(), &lockedBuffer{}
	remotes := remoteHosts(cfg, testutil.NewRecordingRunner(t))
	h, ok := remotes[hgHost]
	if !ok || len(remotes) != 1 || h.FS == nil || h.FaninPath != "/opt/fanin" || h.Workdir != "/srv/fanin" || h.TunnelPort != 7421 {
		t.Errorf("remotes = %+v, want build1 with its keys", remotes)
	}
	got := wiredHosts(remotes, slog.New(slog.NewTextHandler(logs, nil)))
	if diff := cmp.Diff(map[string]bool{hgHost: true}, got); diff != "" {
		t.Errorf("wired (-want +got):\n%s", diff)
	}
	for _, want := range []string{"level=WARN", "run directories", "host=" + hgHost} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log %q lacks %q", logs, want)
		}
	}
	host := cfg.Hosts[hgHost]
	host.Address = ""
	cfg.Hosts[hgHost] = host
	if got := remoteHosts(cfg, testutil.NewRecordingRunner(t)); len(got) != 0 {
		t.Errorf("remotes without an address = %v, want none", got)
	}
	if _, err := hostRunners(cfg, nil)(hgHost); !errors.Is(err, errNoPushHost) {
		t.Errorf("runner of a host without address = %v, want errNoPushHost", err)
	}
}

// see SCENARIOS RH-39
func TestRH39MirrorFeedSetsTheFetchRefspecOnce(t *testing.T) {
	r, dir := testutil.NewRecordingRunner(t), t.TempDir()
	defer r.Done()
	f := newMirrorFeed(hgConfig(), r, func(config.Project) string { return dir })
	f.Host = func(string) (mirror.Host, error) {
		return mirror.Host{Name: hgHost, Address: "w@b", Runner: r, SSHCommand: "ssh"}, nil
	}
	p := hgConfig().Projects[0]
	feed := func() {
		r.Expect([]string{gitProgram, "init", "-q", hgClone}, testutil.Reply{})
		r.Expect([]string{gitProgram, "-C", dir, gitFetch, hgQuiet, mirrorRemote, "+refs/heads/main:refs/remotes/origin/main"}, testutil.Reply{})
		r.Expect([]string{gitProgram, "-C", dir, gitPush, hgQuiet, "w@b:" + hgClone,
			"+refs/remotes/origin/main:refs/remotes/origin/main"}, testutil.Reply{})
	}
	set := []string{gitProgram, "-C", dir, "config", "remote.origin.fetch", mirrorFetchSpec}
	feed()
	r.Expect(set, testutil.Reply{ExitCode: 4})
	if err := f.Feed(t.Context(), p, baseBranch); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("Feed with an unwritable mirror = %v, want an error naming it", err)
	}
	feed()
	r.Expect(set, testutil.Reply{})
	feed()
	for range 2 {
		if err := f.Feed(t.Context(), p, baseBranch); err != nil {
			t.Fatal(err)
		}
	}
	r.Expect([]string{gitProgram, "init", "-q", hgClone}, testutil.Reply{ExitCode: 255})
	if err := f.Feed(t.Context(), p, baseBranch); !errors.Is(err, mirror.ErrFeed) {
		t.Errorf("Feed to a dead host = %v, want ErrFeed", err)
	}
}

// see SCENARIOS RH-11
func TestRH11SkillsOfARemoteWorktreeAreCopiedToTheHost(t *testing.T) {
	r := testutil.NewRecordingRunner(t)
	fsys := &skillHost{}
	s := hostSkills{skillProvisioner: skillProvisioner{runner: r}, live: hgConfig(), owner: hgOwner,
		files: sched.Files{Dir: t.TempDir(), Remotes: map[string]sched.RemoteHost{hgHost: {FS: fsys}}}}
	dir, err := s.Provision(t.Context(), hgTree, hgSkill)
	if err != nil || !strings.HasPrefix(dir, hgTree) {
		t.Fatalf("Provision = %q, %v; want a directory beside the worktree", dir, err)
	}
	if len(fsys.cmds) != 1 || len(fsys.cmds[0].Stdin) == 0 || !slices.Contains(fsys.cmds[0].Argv, dir) {
		t.Errorf("host commands = %v, want one that unpacks into %s", fsys.cmds, dir)
	}
	if _, err := os.Stat(hgTree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want nothing written here", hgTree, err)
	}
	if err := s.RemoveLegacy(t.Context(), slog.New(slog.DiscardHandler), hgTree); err != nil || len(r.Calls()) != 0 {
		t.Errorf("RemoveLegacy = %v with calls %v, want nothing to do", err, r.Calls())
	}
	if _, err := s.Provision(t.Context(), hgTree, "no-such-skill"); err == nil {
		t.Error("Provision of an unknown skill = nil, want an error")
	}
	if _, err := s.Provision(t.Context(), hgClone+"-9-gone", hgSkill); !errors.Is(err, sched.ErrTreeHost) {
		t.Errorf("Provision in a tree of no task = %v, want ErrTreeHost", err)
	}
	if err := s.RemoveLegacy(t.Context(), slog.New(slog.DiscardHandler), hgClone+"-9-gone"); !errors.Is(err, sched.ErrTreeHost) {
		t.Errorf("RemoveLegacy in a tree of no task = %v, want ErrTreeHost", err)
	}
	local := filepath.Join(t.TempDir(), "tree")
	if dir, err := s.Provision(t.Context(), local, hgSkill); err != nil || len(fsys.cmds) != 1 {
		t.Errorf("local Provision = %q, %v with %d host commands; want it built here", dir, err, len(fsys.cmds))
	}
}

// skillHost is a worker host that records its commands.
type skillHost struct {
	sched.HostFS
	cmds []runtime.Cmd
}

func (h *skillHost) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	h.cmds = append(h.cmds, cmd)
	return runtime.Result{}, nil
}
