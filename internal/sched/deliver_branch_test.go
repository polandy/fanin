package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	rhBranch   = "feat/rh-alpha"
	rhHost     = "box"
	rhAddress  = "fanin@example.org"
	rhSSH      = "ssh -o BatchMode=yes -o ConnectTimeout=15"
	rhMirror   = "/state/mirror-box/alpha.git"
	rhWorktree = "/w/alpha-rh"
	rhSHA      = "0123456789abcdef0123456789abcdef01234567"
	rhURL      = "https://github.com/owner/alpha/pull/42"
	rhTitle    = "feat: remote alpha"
	rhBody     = "Body from the worker."
	rhRevParse = "rev-parse"
	rhOrigin   = "origin"
	rhTaskID   = "t-1"
)

var (
	rhRef       = RemoteRefPrefix + rhBranch
	rhFetchArgv = []string{gitBin, "-C", rhMirror, "fetch", "-q", rhAddress + ":" + rhWorktree,
		"+refs/heads/" + rhBranch + ":" + rhRef}
	rhRevArgv  = []string{gitBin, "-C", rhMirror, rhRevParse, "--verify", rhRef + "^{commit}"}
	rhPushArgv = []string{gitBin, "-C", rhMirror, "push", "-q", rhOrigin, rhRef + ":refs/heads/" + rhBranch}
	rhSubjArgv = []string{gitBin, "-C", rhMirror, "log", "-1", "--format=%s", rhRef}
)

// rhForge lists open PRs and records the PRs it opens; openErr fails Open.
type rhForge struct {
	open    []forge.PR
	listErr error
	openErr error
	opened  []forge.OpenRequest
	// protected names the branches the forge protects; protErr fails the read.
	protected []string
	protErr   error
	// body is the live body of every PR, prErr fails its read; textErr fails SetText, texts records it.
	body    string
	prErr   error
	textErr error
	texts   []rhText
}

// rhText is one SetText call.
type rhText struct {
	PR          int
	Title, Body string
}

func (f *rhForge) PR(_ context.Context, repo string, n int) (forge.PR, error) {
	return forge.PR{Repo: repo, Number: n, Body: f.body}, f.prErr
}

func (f *rhForge) SetText(_ context.Context, _ string, n int, title, body string) error {
	f.texts = append(f.texts, rhText{PR: n, Title: title, Body: body})
	return f.textErr
}

func (f *rhForge) BranchProtected(_ context.Context, _, branch string) (bool, error) {
	return slices.Contains(f.protected, branch), f.protErr
}

func (f *rhForge) ListOpen(context.Context, string) ([]forge.PR, error) { return f.open, f.listErr }

func (f *rhForge) Open(_ context.Context, req forge.OpenRequest) (int, error) {
	if f.openErr != nil {
		return 0, f.openErr
	}
	f.opened = append(f.opened, req)
	return prNumber, nil
}

func rhProject() config.Project {
	return config.Project{Name: projAlpha, Path: pathAlpha, Forge: "gh", Base: baseMain, Host: rhHost}
}

func rhRequest(p config.Project) PushRequest {
	return PushRequest{Project: p, Task: model.Task{ID: rhTaskID, Project: p.Name},
		Run: model.Run{ID: "r-1", TaskID: rhTaskID, Branch: rhBranch, Hint: "rh alpha"}, Branch: rhBranch}
}

// rhDelivery is a BranchDelivery on a recording local runner, a host whose runner must stay unused and f.
type rhDelivery struct {
	local, remote *testutil.RecordingRunner
	feed          *fakeFeed
	d             BranchDelivery
}

func newRHDelivery(t *testing.T, f *rhForge) rhDelivery {
	t.Helper()
	local, remote := testutil.NewRecordingRunner(t), testutil.NewRecordingRunner(t)
	feed := &fakeFeed{}
	d := BranchDelivery{
		Local: lfsProbe{local},
		Forge: func(context.Context, config.Project) (PushForge, error) { return f, nil },
		Repo:  func(context.Context, config.Project) (string, error) { return ocRepo, nil },
		PRURL: func(_ config.Project, repo string, n int) string {
			if repo != ocRepo || n != prNumber {
				return ""
			}
			return rhURL
		},
		Mirror: func(config.Project) string { return rhMirror },
		Feed:   feed,
		Host: func(name string) (mirror.Host, error) {
			if name != rhHost {
				return mirror.Host{}, errors.New("unknown host " + name)
			}
			return mirror.Host{Name: rhHost, Address: rhAddress, Runner: remote, SSHCommand: rhSSH}, nil
		},
		Worktree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return rhWorktree, true, nil
		},
	}
	return rhDelivery{local: local, remote: remote, feed: feed, d: d}
}

// expectRemotePush scripts the fetch, rev-parse and push of a remote delivery; push answers pushReply.
func (h rhDelivery) expectRemotePush(pushReply testutil.Reply) {
	h.local.Expect(rhFetchArgv, testutil.Reply{})
	h.local.Expect(rhRevArgv, testutil.Reply{Stdout: rhSHA + "\n"})
	h.local.Expect(rhPushArgv, pushReply)
}

// assertNothingOnHost checks that the host runner ran nothing and no local call wrote to the host: the fetch is the
// only call naming the host, it reads, and it carries no secret beyond the ssh command (RH-23).
func (h rhDelivery) assertNothingOnHost(t *testing.T) {
	t.Helper()
	if calls := h.remote.Calls(); len(calls) != 0 {
		t.Errorf("host runner ran %q, want nothing on the host", calls)
	}
	for _, c := range h.local.Calls() {
		if len(c.Stdin) != 0 {
			t.Errorf("%q got stdin %q, want none", c.Argv, c.Stdin)
		}
		names := slices.ContainsFunc(c.Argv, func(a string) bool { return strings.Contains(a, rhAddress) })
		if !names {
			if len(c.Env) != 0 {
				t.Errorf("%q got env %q, want none", c.Argv, c.Env)
			}
			continue
		}
		if !slices.Contains(c.Argv, "fetch") {
			t.Errorf("%q names the host and is no fetch; nothing may be written to the host", c.Argv)
		}
		if want := []string{mirror.EnvSSHCommand + "=" + rhSSH}; !slices.Equal(c.Env, want) {
			t.Errorf("fetch env = %q, want only %q", c.Env, want)
		}
	}
}

func TestRH23RemoteDeliveryFetchesIntoTheMirrorAndPushesFastForwardOnly(t *testing.T) {
	f := &rhForge{}
	h := newRHDelivery(t, f)
	h.expectRemotePush(testutil.Reply{})
	h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: rhTitle + "\n"})

	got, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	h.local.Done()
	want := faninmcp.PushAnswer{Pushed: rhSHA, PR: prNumber, URL: rhURL, Opened: true}
	if got != want {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
	for _, c := range h.local.Calls() {
		if slices.Contains(c.Argv, "push") && (slices.Contains(c.Argv, "--force") || slices.Contains(c.Argv, "-f") ||
			strings.HasPrefix(c.Argv[len(c.Argv)-1], "+")) {
			t.Errorf("push %q is forced", c.Argv)
		}
	}
	h.assertNothingOnHost(t)
}

func TestRH23NonFastForwardIsRejectedWithoutRetryOrPR(t *testing.T) {
	f := &rhForge{}
	h := newRHDelivery(t, f)
	h.expectRemotePush(testutil.Reply{ExitCode: 1, Stderr: rhRejected})

	_, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
	if !errors.Is(err, ErrPushRejected) {
		t.Fatalf("err = %v, want ErrPushRejected", err)
	}
	h.local.Done()
	if !strings.Contains(err.Error(), "must not rewrite") {
		t.Errorf("err = %v, want it to tell the worker not to rewrite its branch", err)
	}
	pushes := 0
	for _, c := range h.local.Calls() {
		if slices.Contains(c.Argv, "push") {
			pushes++
		}
	}
	if pushes != 1 {
		t.Errorf("%d pushes, want exactly 1 (no retry, no force)", pushes)
	}
	if len(f.opened) != 0 {
		t.Errorf("opened %+v after a rejected push, want none", f.opened)
	}
	h.assertNothingOnHost(t)
}

func TestRH25SecondPushReusesTheOpenPR(t *testing.T) {
	f := &rhForge{}
	h := newRHDelivery(t, f)
	h.expectRemotePush(testutil.Reply{})
	h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: rhTitle + "\n"})
	first, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
	if err != nil {
		t.Fatalf("first Deliver: %v", err)
	}
	f.open = []forge.PR{{Number: 7, HeadBranch: "feat/other"}, {Number: prNumber, HeadBranch: rhBranch}}
	h.expectRemotePush(testutil.Reply{})

	second, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
	if err != nil {
		t.Fatalf("second Deliver: %v", err)
	}
	h.local.Done()
	if !first.Opened || second.Opened {
		t.Errorf("opened = %t then %t, want true then false", first.Opened, second.Opened)
	}
	if second.PR != first.PR || second.URL != rhURL {
		t.Errorf("second answer = %+v, want PR %d at %s", second, first.PR, rhURL)
	}
	if len(f.opened) != 1 {
		t.Errorf("opened %d PRs, want 1", len(f.opened))
	}
}

func TestRH25FirstPushOpensWithTheWorkersTitleAndBody(t *testing.T) {
	for _, tc := range []struct {
		name, title, body string
		want              forge.OpenRequest
	}{
		{name: "worker_text", title: rhTitle, body: rhBody,
			want: forge.OpenRequest{Repo: ocRepo, Head: rhBranch, Base: baseMain, Title: rhTitle, Body: rhBody}},
		{name: "defaults", want: forge.OpenRequest{Repo: ocRepo, Head: rhBranch, Base: baseMain, Title: "fix: subject",
			Body: PushPRBody(rhRequest(rhProject()))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rhForge{}
			h := newRHDelivery(t, f)
			h.expectRemotePush(testutil.Reply{})
			if tc.title == "" {
				h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: "fix: subject\n"})
			}
			req := rhRequest(rhProject())
			req.Title, req.Body = tc.title, tc.body
			if _, err := h.d.Deliver(t.Context(), req); err != nil {
				t.Fatalf("Deliver: %v", err)
			}
			h.local.Done()
			if diff := cmp.Diff([]forge.OpenRequest{tc.want}, f.opened); diff != "" {
				t.Errorf("opened (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRH25LocalRunPushesFromTheCheckout(t *testing.T) {
	f := &rhForge{open: []forge.PR{{Number: prNumber, HeadBranch: rhBranch}}}
	h := newRHDelivery(t, f)
	p := rhProject()
	p.Host = config.HostLocal
	ref := "refs/heads/" + rhBranch
	h.local.Expect([]string{gitBin, "-C", pathAlpha, rhRevParse, "--verify", ref + "^{commit}"}, testutil.Reply{Stdout: rhSHA + "\n"})
	h.local.Expect([]string{gitBin, "-C", pathAlpha, "push", "-q", rhOrigin, ref + ":" + ref}, testutil.Reply{})

	got, err := h.d.Deliver(t.Context(), rhRequest(p))
	if err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	h.local.Done()
	if want := (faninmcp.PushAnswer{Pushed: rhSHA, PR: prNumber, URL: rhURL}); got != want {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
	h.assertNothingOnHost(t)
}

func TestRH25EveryFailedStepIsAnErrorNamingIt(t *testing.T) {
	errBoom := errors.New("boom")
	for _, tc := range []struct {
		name   string
		setup  func(h *rhDelivery, f *rhForge)
		wantIs error
		want   string
	}{
		{name: "host_unknown", setup: func(h *rhDelivery, _ *rhForge) {
			h.d.Host = func(string) (mirror.Host, error) { return mirror.Host{}, errBoom }
		}, wantIs: ErrPushFetch, want: "hosts.yaml"},
		{name: "no_worktree", setup: func(h *rhDelivery, _ *rhForge) {
			h.d.Worktree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
				return "", false, nil
			}
		}, wantIs: ErrPushFetch, want: "no worktree"},
		{name: "worktree_unreadable", setup: func(h *rhDelivery, _ *rhForge) {
			h.d.Worktree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
				return "", false, errBoom
			}
		}, wantIs: errBoom, want: "worktree"},
		{name: "forge_unresolved", setup: func(h *rhDelivery, _ *rhForge) {
			h.d.Forge = func(context.Context, config.Project) (PushForge, error) { return nil, errBoom }
		}, wantIs: errBoom, want: "forge"},
		{name: "host_unreachable", setup: func(h *rhDelivery, _ *rhForge) {
			h.local.Expect(rhFetchArgv, testutil.Reply{ExitCode: 128, Stderr: "ssh: connect to host example.org: No route to host"})
		}, wantIs: ErrPushFetch, want: "fetch"},
		{name: "no_commit", setup: func(h *rhDelivery, _ *rhForge) {
			h.local.Expect(rhFetchArgv, testutil.Reply{})
			h.local.Expect(rhRevArgv, testutil.Reply{ExitCode: 128})
		}, wantIs: ErrPushFetch, want: rhRevParse},
		{name: "repo_unreadable", setup: func(h *rhDelivery, _ *rhForge) {
			h.d.Repo = func(context.Context, config.Project) (string, error) { return "", errBoom }
		}, wantIs: errBoom, want: "repo"},
		{name: "list_fails", setup: func(h *rhDelivery, f *rhForge) {
			h.expectRemotePush(testutil.Reply{})
			f.listErr = errBoom
		}, wantIs: errBoom, want: "list the open PRs"},
		{name: "subject_fails", setup: func(h *rhDelivery, _ *rhForge) {
			h.expectRemotePush(testutil.Reply{})
			h.local.Expect(rhSubjArgv, testutil.Reply{ExitCode: 128})
		}, want: "subject"},
		{name: "open_fails", setup: func(h *rhDelivery, f *rhForge) {
			h.expectRemotePush(testutil.Reply{})
			h.local.Expect(rhSubjArgv, testutil.Reply{Stdout: rhTitle + "\n"})
			f.openErr = errBoom
		}, wantIs: errBoom, want: "open the PR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rhForge{}
			h := newRHDelivery(t, f)
			tc.setup(&h, f)
			got, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
			if err == nil {
				t.Fatalf("Deliver = %+v, want an error", got)
			}
			h.local.Done()
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Errorf("err = %v, want it to wrap %v", err, tc.wantIs)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to name %q", err, tc.want)
			}
			if got != (faninmcp.PushAnswer{}) {
				t.Errorf("answer = %+v, want none on an error", got)
			}
			h.assertNothingOnHost(t)
		})
	}
}

func TestRH25PushPRBodyNamesTaskAndRun(t *testing.T) {
	body := PushPRBody(rhRequest(rhProject()))
	for _, w := range []string{rhTaskID, "r-1", PushToolName} {
		if !strings.Contains(body, w) {
			t.Errorf("body %q does not name %q", body, w)
		}
	}
}

// see SCENARIOS RH-24
func TestRH24ProtectedBranchIsRefusedBeforeAnyPush(t *testing.T) {
	boom := errors.New("forge down")
	for _, tc := range []struct {
		name string
		f    *rhForge
		want error
	}{
		{"the forge protects it", &rhForge{protected: []string{rhBranch}}, faninmcp.ErrPushRefused},
		{"the forge cannot be read", &rhForge{protErr: boom}, boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRHDelivery(t, tc.f)
			got, err := h.d.Deliver(t.Context(), rhRequest(rhProject()))
			if !errors.Is(err, tc.want) || got != (faninmcp.PushAnswer{}) || !strings.Contains(err.Error(), rhBranch) {
				t.Fatalf("Deliver = %+v, %v; want %v naming the branch", got, err, tc.want)
			}
			if calls := h.local.Calls(); len(calls) != 0 || len(tc.f.opened) != 0 {
				t.Errorf("git %v and %d PRs, want neither", calls, len(tc.f.opened))
			}
		})
	}
}
