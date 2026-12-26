package mirror_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
)

// fakeRunner records each argv with its env and fails the call whose argv contains failOn.
type fakeRunner struct {
	mu     sync.Mutex
	calls  []runtime.Cmd
	failOn string
	err    error
}

func (f *fakeRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, cmd)
	if f.failOn != "" && slices.Contains(cmd.Argv, f.failOn) {
		return runtime.Result{}, f.err
	}
	return runtime.Result{}, nil
}

func (f *fakeRunner) argvs() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, strings.Join(c.Argv, " "))
	}
	return out
}

const (
	hostName  = "build1"
	address   = "andy@build1"
	clonePath = "/srv/fanin/alpha"
	sshCmd    = "ssh -o BatchMode=yes -o ConnectTimeout=15"
)

func setup(t *testing.T, origin string) (*mirror.Feeder, *fakeRunner, *fakeRunner, string) {
	t.Helper()
	local, host := &fakeRunner{}, &fakeRunner{}
	dir := filepath.Join(t.TempDir(), "mirrors", hostName, "alpha.git")
	f := &mirror.Feeder{
		Local: local,
		Host: func(name string) (mirror.Host, error) {
			if name != hostName {
				return mirror.Host{}, errors.New("unknown host " + name)
			}
			return mirror.Host{Name: hostName, Address: address, Runner: host, SSHCommand: sshCmd}, nil
		},
		Dir:    func(config.Project) string { return dir },
		Origin: func(config.Project) string { return origin },
	}
	return f, local, host, dir
}

func project() config.Project {
	return config.Project{Name: "alpha", Path: clonePath, Host: hostName, Base: "main"}
}

func TestMirrorPathRH6(t *testing.T) {
	for name, tc := range map[string]struct {
		host config.Host
		want string
	}{
		"default": {config.Host{Name: "build1"}, "/state/mirrors/build1/alpha.git"},
		"custom":  {config.Host{Name: "build1", MirrorDir: "m/x"}, "/state/m/x/alpha.git"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := mirror.Path("/state", tc.host, "alpha"); got != tc.want {
				t.Errorf("Path = %q, want %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS RH-8
func TestFeedFetchesThenPushesRH8(t *testing.T) {
	f, local, host, dir := setup(t, "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.Feed(context.Background(), project(), "main", "feat/x"); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	want := []string{
		"git -C " + dir + " fetch --quiet origin +refs/heads/main:refs/remotes/origin/main +refs/heads/feat/x:refs/remotes/origin/feat/x",
		"git -C " + dir + " push --quiet " + address + ":" + clonePath +
			" +refs/remotes/origin/main:refs/remotes/origin/main +refs/remotes/origin/feat/x:refs/remotes/origin/feat/x",
	}
	if diff := cmp.Diff(want, local.argvs()); diff != "" {
		t.Errorf("local argv (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"git init -q " + clonePath}, host.argvs()); diff != "" {
		t.Errorf("host argv (-want +got):\n%s", diff)
	}
	push := local.calls[1]
	if diff := cmp.Diff([]string{"GIT_SSH_COMMAND=" + sshCmd}, push.Env); diff != "" {
		t.Errorf("push env (-want +got):\n%s", diff)
	}
}

// see SCENARIOS RH-8
func TestFeedOnlyTargetsRemoteTrackingRefsRH8(t *testing.T) {
	f, local, _, dir := setup(t, "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.Feed(context.Background(), project(), "main", "feat/x"); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	for _, c := range local.calls {
		for _, a := range c.Argv {
			if strings.Contains(a, "refs/heads/") && !strings.HasPrefix(a, "+refs/heads/") {
				t.Errorf("argv %v names refs/heads outside a fetch source", c.Argv)
			}
		}
	}
	for _, a := range local.calls[1].Argv[len(local.calls[1].Argv)-2:] {
		src, dst, ok := strings.Cut(strings.TrimPrefix(a, "+"), ":")
		if !ok || !strings.HasPrefix(src, "refs/remotes/origin/") || src != dst {
			t.Errorf("push refspec %q is not refs/remotes/origin/<b>:refs/remotes/origin/<b>", a)
		}
	}
}

// see SCENARIOS RH-8
func TestFeedRefusesRefsHeadsRH8(t *testing.T) {
	for _, ref := range []string{"refs/heads/main", "refs/remotes/origin/main", "", "a:b", "+main", "a b", "../x", "a..b"} {
		t.Run(ref, func(t *testing.T) {
			f, local, host, _ := setup(t, "")
			err := f.Feed(context.Background(), project(), "main", ref)
			if !errors.Is(err, mirror.ErrRefused) {
				t.Fatalf("Feed(%q) = %v, want ErrRefused", ref, err)
			}
			if n := len(local.calls) + len(host.calls); n != 0 {
				t.Errorf("a refused ref ran %d commands, want none", n)
			}
		})
	}
	t.Run("base", func(t *testing.T) {
		f, local, _, _ := setup(t, "")
		if err := f.Feed(context.Background(), project(), "refs/heads/main"); !errors.Is(err, mirror.ErrRefused) {
			t.Fatalf("Feed = %v, want ErrRefused", err)
		}
		if len(local.calls) != 0 {
			t.Errorf("a refused base ran %v", local.argvs())
		}
	})
}

func TestFeedCreatesMissingMirrorRH6(t *testing.T) {
	f, local, _, dir := setup(t, "git@forge.example:acme/alpha.git")
	if err := f.Feed(context.Background(), project(), "main"); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if got, want := local.argvs()[0], "git clone --bare --quiet git@forge.example:acme/alpha.git "+dir; got != want {
		t.Errorf("first call = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Dir(dir)); err != nil {
		t.Errorf("mirror parent not made: %v", err)
	}
}

// see SCENARIOS RH-8
func TestFeedMissingMirrorWithoutOriginFailsRH8(t *testing.T) {
	f, local, _, dir := setup(t, "")
	err := f.Feed(context.Background(), project(), "main")
	if !errors.Is(err, mirror.ErrNoMirror) {
		t.Fatalf("Feed = %v, want ErrNoMirror", err)
	}
	for _, s := range []string{"alpha", dir} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
	if len(local.calls) != 0 {
		t.Errorf("ran %v, want nothing", local.argvs())
	}
}

// see SCENARIOS RH-10
func TestFeedFailuresBlockTheStartRH10(t *testing.T) {
	unreachable := errors.Join(sshexec.ErrHostUnreachable, errors.New("ssh could not connect"))
	gitFail := &runtime.ExitError{Argv: []string{"git"}, Code: 128, StderrTail: "fatal: boom"}
	for name, tc := range map[string]struct {
		onHost bool
		failOn string
		err    error
		is     error
	}{
		"host unreachable": {true, "init", unreachable, sshexec.ErrHostUnreachable},
		"host git failed":  {true, "init", gitFail, mirror.ErrFeed},
		"fetch failed":     {false, "fetch", gitFail, mirror.ErrFeed},
		"push failed":      {false, "push", gitFail, mirror.ErrFeed},
		"clone failed":     {false, "clone", gitFail, mirror.ErrFeed},
		"push unreachable": {false, "push", unreachable, sshexec.ErrHostUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			f, local, host, dir := setup(t, "git@forge.example:acme/alpha.git")
			if tc.failOn != "clone" {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			r := local
			if tc.onHost {
				r = host
			}
			r.failOn, r.err = tc.failOn, tc.err
			err := f.Feed(context.Background(), project(), "main")
			if !errors.Is(err, tc.is) || !errors.Is(err, mirror.ErrFeed) {
				t.Fatalf("Feed = %v, want ErrFeed and %v", err, tc.is)
			}
			for _, s := range []string{hostName, "fix"} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q lacks %q", err, s)
				}
			}
		})
	}
}

// see SCENARIOS RH-8
func TestFeedUnknownHostFailsClosedRH8(t *testing.T) {
	f, local, _, _ := setup(t, "")
	p := project()
	p.Host = "nowhere"
	err := f.Feed(context.Background(), p, "main")
	if !errors.Is(err, mirror.ErrFeed) || !strings.Contains(err.Error(), "nowhere") {
		t.Fatalf("Feed = %v, want ErrFeed naming the host", err)
	}
	if len(local.calls) != 0 {
		t.Errorf("ran %v", local.argvs())
	}
}

// see SCENARIOS RH-10
func TestFeedPushOverADroppedSSHIsUnreachableRH10(t *testing.T) {
	gitFail := &runtime.ExitError{Argv: []string{"git"}, Code: 128, StderrTail: "ssh: connect to host build1: timed out"}
	for name, tc := range map[string]struct {
		probe       error
		unreachable bool
	}{
		"host gone":  {errors.Join(sshexec.ErrHostUnreachable, errors.New("ssh could not connect")), true},
		"host there": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, local, host, dir := setup(t, "")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			local.failOn, local.err = "push", gitFail
			host.failOn, host.err = "true", tc.probe
			err := f.Feed(context.Background(), project(), "main")
			if !errors.Is(err, mirror.ErrFeed) || errors.Is(err, sshexec.ErrHostUnreachable) != tc.unreachable {
				t.Fatalf("Feed = %v, want unreachable %v", err, tc.unreachable)
			}
		})
	}
}
