//go:build integration

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/version"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	rhProjectName = "gamma"
	rhHostName    = "box"
	rhSSHAddress  = "worker@example.org"
	rhRepo        = "acme/" + rhProjectName
	rhForgeEnv    = "RH_FORGE_TOKEN"
	rhForgeAuth   = "forge-7d1f"
	rhTerminal    = "box/t7"
	rhPR          = 7
	rhBuild       = "v0.0.0-rh"
	rhStatusAt    = "2026-03-04T05:00:00Z"
)

// rhFakeSSH runs the remote command in the host's own environment and logs argv and stdin; the tunnel blocks until
// it is killed.
const rhFakeSSH = `#!/bin/sh
rec=$(mktemp "$RH_LOG/ssh.XXXXXX")
printf '%s\n' "$@" > "$rec"
while :; do
  case $1 in
  -N) tunnel=1; shift ;;
  -o | -R) shift 2 ;;
  *) break ;;
  esac
done
[ -z "$tunnel" ] || exec cat "$RH_LOG/hold"
[ "$1" = "` + rhSSHAddress + `" ] || { echo "unknown address $1" >&2; exit 255; }
shift
run="env -i PATH=$PATH HOME=$RH_HOME GIT_CONFIG_NOSYSTEM=1 GIT_PROTOCOL=$GIT_PROTOCOL sh -c"
if [ "$1" = -- ]; then
  shift
  cat > "$rec.stdin"
  exec $run "$*" < "$rec.stdin"
fi
exec $run "$*"
`

// rhFakeHC is hc with one terminal whose claude works until the terminal is closed.
const rhFakeHC = `#!/bin/sh
rec=$(mktemp "$RH_LOG/hc.XXXXXX")
printf '%s\n' "$@" > "$rec"
case $1 in
run) echo '{"address":"` + rhTerminal + `","state":"live"}' ;;
events)
  echo '{"seq":1,"terminals":[{"address":"` + rhTerminal + `","state":"live","reported":true,"status":{"state":"working"}}]}'
  exec cat "$RH_LOG/hold" ;;
*) echo '{}' ;;
esac
`

// rhBox is a worker host in a temp directory: its files, the call log of the fakes and the control host's origin.
type rhBox struct {
	t                      *testing.T
	host, log, origin, dir string
}

func (b rhBox) git(dir string, args ...string) string {
	b.t.Helper()
	cmd := osexec.CommandContext(b.t.Context(), gitProgram, append([]string{"-c", "user.name=w", "-c", "user.email=w@example.org"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %q in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (b rhBox) write(path, body string, perm os.FileMode) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		b.t.Fatal(err)
	}
}

// records returns the logged calls of the fake name, one joined argv each, or their stdin.
func (b rhBox) records(name string, stdin bool) []string {
	b.t.Helper()
	files, err := filepath.Glob(filepath.Join(b.log, name+".*"))
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, ".stdin") != stdin {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			b.t.Fatal(err)
		}
		out = append(out, string(data))
	}
	return out
}

// newRHBox makes the origin, the control-side mirror, the fakes on PATH and a config with one remote project.
func newRHBox(t *testing.T, forgeURL, origin string, tunnelPort int) rhBox {
	t.Helper()
	root := t.TempDir()
	b := rhBox{t: t, host: filepath.Join(root, "host"), log: filepath.Join(root, "log"), dir: filepath.Join(root, "control"),
		origin: origin}
	for _, d := range []string{b.host, b.log, b.dir, filepath.Join(b.host, "home")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := osexec.CommandContext(t.Context(), "mkfifo", filepath.Join(b.log, "hold")).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	// The runner hands children no variable of the test, so the fakes name their directories themselves.
	dirs := strings.NewReplacer("$RH_LOG", b.log, "$RH_HOME", filepath.Join(b.host, "home"))
	b.write(filepath.Join(bin, "ssh"), dirs.Replace(rhFakeSSH), 0o700)
	b.write(filepath.Join(bin, hc.Program), dirs.Replace(rhFakeHC), 0o700)
	// The host's fanin only answers the health probe; a version stamp makes both sides one build.
	built := version.Version
	version.Version = rhBuild
	t.Cleanup(func() { version.Version = built })
	faninPath := filepath.Join(b.host, "bin", "fanin")
	answer, err := json.Marshal(hosthealth.Answer{Version: hosthealth.BuildVersion(), Protocol: faninmcp.Protocol,
		Tunnel: hosthealth.TunnelOK})
	if err != nil {
		t.Fatalf("encode the probe answer: %v", err)
	}
	b.write(faninPath, "#!/bin/sh\necho '"+string(answer)+"'\n", 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	seed := filepath.Join(root, "seed")
	b.git(root, "init", "-q", "-b", "main", seed)
	b.write(filepath.Join(seed, "README.md"), "gamma\n", 0o600)
	b.git(seed, "add", ".")
	b.git(seed, "commit", "-q", "-m", "chore: start")
	b.git(root, "clone", "-q", "--bare", seed, origin)
	b.git(root, "clone", "-q", "--bare", origin, filepath.Join(b.dir, StateDir, "mirrors", rhHostName, rhProjectName+".git"))

	files := map[string]string{
		"fanin.yaml":        "listen: 127.0.0.1:0\nstore: fanin.db\nlog:\n  format: text\nowner_token_env: " + tokenEnv + "\n",
		"forges.yaml":       "forges:\n  tea:\n    kind: gitea\n    url: " + forgeURL + "\n    token_env: " + rhForgeEnv + "\n",
		"worker-kinds.yaml": "kinds:\n  claude:\n    runtime: herdr\n",
		"hosts.yaml": fmt.Sprintf("hosts:\n  %s:\n    address: %s\n    fanin_path: %s\n    workdir: %s\n    tunnel_port: %d\n",
			rhHostName, rhSSHAddress, faninPath, filepath.Join(b.host, "fanin"), tunnelPort),
		"projects/" + rhProjectName + ".yaml": "path: " + b.clone() + "\nhost: " + rhHostName +
			"\nforge: tea\nmax_parallel: 1\nloop: fanin\nworker_runtime: hc\n",
	}
	for name, body := range files {
		b.write(filepath.Join(b.dir, name), body, 0o600)
	}
	return b
}

func (b rhBox) clone() string { return filepath.Join(b.host, "src", rhProjectName) }

// rhForgeServer is a Gitea with one repo whose PRs merge into the bare origin; a merged PR closes merged.
type rhForgeServer struct {
	b      *rhBox
	mu     sync.Mutex
	pr     map[string]any
	branch string
	merged bool
	posted []map[string]any
	calls  []string
}

func (f *rhForgeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/repos/"+rhRepo)
	f.calls = append(f.calls, r.Method+" "+path)
	if r.Header.Get("Authorization") != "token "+rhForgeAuth {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var in map[string]any
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	pull := fmt.Sprintf("/pulls/%d", rhPR)
	var out any
	switch {
	case r.Method == http.MethodPost && path == "/pulls":
		f.branch = fmt.Sprint(in["head"])
		f.pr = map[string]any{"title": in["title"], "body": in["body"]}
		out = f.view()
	case r.Method == http.MethodGet && path == "/pulls":
		list := []any{}
		if f.pr != nil && !f.merged {
			list = append(list, f.view())
		}
		out = list
	case r.Method == http.MethodGet && path == pull:
		out = f.view()
	case r.Method == http.MethodGet && path == pull+"/files":
		out = []any{map[string]any{"filename": "docs/gamma.md", "status": "added"}}
	case r.Method == http.MethodGet && path == pull+"/commits":
		out = []any{map[string]any{"commit": map[string]any{"message": "docs: gamma"}}}
	case r.Method == http.MethodGet && path == pull+".diff":
		fmt.Fprint(w, "diff --git a/docs/gamma.md b/docs/gamma.md\nnew file mode 100644\n--- /dev/null\n+++ b/docs/gamma.md\n@@ -0,0 +1 @@\n+gamma\n")
		return
	case r.Method == http.MethodPost && path == pull+"/merge":
		f.b.git(f.b.origin, "update-ref", "refs/heads/main", "refs/heads/"+f.branch)
		f.merged = true
	case strings.HasPrefix(path, "/compare/"):
		out = map[string]any{"total_commits": 0, "commits": []any{}}
	case strings.HasPrefix(path, "/statuses/"):
		f.posted = append(f.posted, map[string]any{"context": in["context"], "status": in["state"], "created_at": rhStatusAt})
	case strings.HasPrefix(path, "/commits/") && strings.HasSuffix(path, "/status"):
		ref := strings.TrimSuffix(strings.TrimPrefix(path, "/commits/"), "/status")
		st := append([]map[string]any{{"context": "ci", "status": "success", "created_at": rhStatusAt}}, f.posted...)
		out = map[string]any{"sha": f.b.git(f.b.origin, "rev-parse", ref), "total_count": len(st), "statuses": st}
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/branches/"):
		f.b.git(f.b.origin, "update-ref", "-d", "refs/heads/"+strings.TrimPrefix(path, "/branches/"))
		w.WriteHeader(http.StatusNoContent)
		return
	case path == "/branch_protections":
		out = []any{}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		f.b.t.Error(err)
	}
}

func (f *rhForgeServer) view() map[string]any {
	v := map[string]any{"number": rhPR, "title": f.pr["title"], "body": f.pr["body"], "state": "open", "merged": false,
		"mergeable": true, "html_url": "https://tea.example.org/" + rhRepo + "/pulls/7", "base": map[string]any{"ref": "main"}}
	head := map[string]any{"ref": f.branch, "sha": f.b.git(f.b.origin, "rev-parse", "refs/heads/main")}
	if f.merged {
		v["state"], v["merged"] = "closed", true
	} else {
		head["sha"] = f.b.git(f.b.origin, "rev-parse", "refs/heads/"+f.branch)
	}
	v["head"] = head
	return v
}

func (f *rhForgeServer) state() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "forge calls:\n  " + strings.Join(f.calls, "\n  ") + "\n"
}

// localCalls records what fanind runs on the control host itself; pruned closes after the cleanup's last command.
type localCalls struct {
	exec.Runner
	pruned chan struct{}
	once   sync.Once
	mu     sync.Mutex
	cmds   []runtime.Cmd
}

func (l *localCalls) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	l.mu.Lock()
	l.cmds = append(l.cmds, cmd)
	l.mu.Unlock()
	res, err := l.Runner.Run(ctx, cmd)
	if slices.Contains(cmd.Argv, "prune") && slices.Contains(cmd.Argv, "remote") {
		l.once.Do(func() { close(l.pruned) })
	}
	return res, err
}

// probeClock tells armed of each wait for a first probe, so the test steps the clock once both are set.
type probeClock struct {
	*clock.Manual
	armed chan struct{}
}

func (c *probeClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	if d == hosthealth.ProbeFirst {
		select {
		case c.armed <- struct{}{}:
		default:
		}
	}
	return ch
}

// TestRH9RemoteTaskFromStartToMergedPR drives one task on a worker host behind a fake ssh and hc: the base is fed, the
// worktree prepared there, fanin_push delivered by fanind, the PR merged and the worktree reaped (RH-9, RH-39).
// see SCENARIOS RH-9
func TestRH9RemoteTaskFromStartToMergedPR(t *testing.T) {
	tunnel, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fg := &rhForgeServer{}
	srv := httptest.NewServer(fg)
	defer srv.Close()
	addr, ok := tunnel.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("tunnel address %v", tunnel.Addr())
	}
	b := newRHBox(t, srv.URL, filepath.Join(t.TempDir(), "acme", rhProjectName+".git"), addr.Port)
	fg.b = &b

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := signalRuntime{observed: make(chan runtime.RunHandle, 1), stopped: make(chan runtime.RunHandle, 1)}
	ready, done := make(chan string, 1), make(chan error, 1)
	logs, local := &lockedBuffer{}, &localCalls{pruned: make(chan struct{})}
	clk := &probeClock{Manual: clock.NewManual(t0), armed: make(chan struct{}, 8)}
	d := deps{getenv: func(k string) string { return map[string]string{tokenEnv: token, rhForgeEnv: rhForgeAuth}[k] },
		logOut: logs, clock: clk, probe: freeLocks{}, ready: func(addr string) { ready <- addr }, runner: local,
		workers: func(_ config.Config, log *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
			rt.WorkerRuntime = hc.New(exec.Runner{}, exec.Streamer{}, clock.NewManual(t0), log, hc.DefaultConfig())
			return rt, idleWorkers{}
		}}
	safego.Go(ctx, slog.New(slog.DiscardHandler), func(ctx context.Context) { done <- run(ctx, []string{flagConfig, b.dir}, d) })
	var listen string
	select {
	case listen = <-ready:
	case err := <-done:
		t.Fatalf("fanind ended before it listened: %v\n%s", err, logs)
	}
	target := &url.URL{Scheme: "http", Host: listen}
	proxy := httptest.NewUnstartedServer(httputil.NewSingleHostReverseProxy(target))
	if err := proxy.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	proxy.Listener = tunnel
	proxy.Start()
	defer proxy.Close()

	api := client.New("http://"+listen, token, nil)
	task, err := api.AddTask(ctx, wire.TaskRequest{Project: rhProjectName, Task: "write docs/gamma.md",
		AllowedPaths: []string{"docs/**"}, AcceptWarnings: true})
	if err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	bound, stop := awaitBound(t, ctx)
	defer stop()
	for range 2 { // the tunnel's and the health monitor's first probe
		select {
		case <-clk.armed:
		case <-bound.Done():
			t.Fatalf("no first probe armed\n%s", logs)
		}
	}
	clk.Advance(hosthealth.ProbeFirst)
	state := func() string {
		return "fanind log:\n" + logs.String() + fg.state() + "ssh:\n" + strings.Join(b.records("ssh", false), "\n") +
			"hc:\n" + strings.Join(b.records("hc", false), "\n")
	}
	await(t, bound, rt.observed, done, state)

	b.claude(bound, state)
	await(t, bound, rt.stopped, done, state)
	select {
	case <-local.pruned:
	case <-bound.Done():
		t.Fatalf("no cleanup after the merge\n%s", state())
	}
	got, err := api.Task(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Task.State != string(model.TaskDone) {
		t.Errorf("task state = %q, want %q\n%s", got.Task.State, model.TaskDone, state())
	}
	if files := b.git(b.origin, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(files, "docs/"+rhProjectName+".md") {
		t.Errorf("origin's main has %q after the merge, want the worker's file", files)
	}
	if heads := b.git(b.origin, "for-each-ref", "--format=%(refname)", "refs/heads"); heads != "refs/heads/main" {
		t.Errorf("origin's branches = %q, want main only", heads)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("run after cancel: %v, want nil", err)
	}
	if strings.Contains(logs.String(), sched.CleanupFailed) {
		t.Errorf("the cleanup after the merge failed\n%s", state())
	}
	b.checkHost(local, state)
}

// claude is the worker of the hc terminal: it reads the MCP config the host got, commits in the worktree, calls
// fanin_push through the tunnel and reports the PR.
func (b rhBox) claude(ctx context.Context, state func() string) {
	t := b.t
	t.Helper()
	var argv []string
	for _, r := range b.records("hc", false) {
		if strings.HasPrefix(r, "run\n") {
			argv = strings.Split(r, "\n")
		}
	}
	after := func(flag string) string {
		if i := slices.Index(argv, flag); i >= 0 && i+1 < len(argv) {
			return argv[i+1]
		}
		t.Fatalf("hc run %q lacks %s", argv, flag)
		return ""
	}
	if got := after("--on"); got != rhHostName {
		t.Errorf("hc run --on %q, want %q", got, rhHostName)
	}
	tree := after("--cwd")
	data, err := os.ReadFile(after("--mcp-config"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg faninmcp.MCPConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	env := cfg.Servers[sched.MCPServerName].Env
	mc, err := faninmcp.NewClient(env[faninmcp.EnvURL], env[faninmcp.EnvRunID], env[faninmcp.EnvRunToken], nil)
	if err != nil {
		t.Fatal(err)
	}
	b.write(filepath.Join(tree, "docs", rhProjectName+".md"), "gamma\n", 0o600)
	b.git(tree, "add", ".")
	b.git(tree, "commit", "-q", "-m", "docs: gamma")
	b.refusedMerge(ctx, mc, tree)
	ans, err := mc.Push(ctx, faninmcp.Push{Branch: b.git(tree, "branch", "--show-current")})
	if err != nil {
		t.Fatalf("fanin_push: %v\n%s", err, state())
	}
	if ans.PR != rhPR || ans.Pushed != b.git(tree, "rev-parse", "HEAD") {
		t.Errorf("fanin_push = %+v, want PR %d of the worktree's head", ans, rhPR)
	}
	if err := mc.Report(ctx, faninmcp.Report{Kind: faninmcp.KindDonePR, PR: ans.PR}); err != nil {
		t.Fatalf("fanin_report: %v\n%s", err, state())
	}
}

// refusedMerge checks that fanin_push refuses a merge that drops the branch's file, then takes the merge back (RH-22).
func (b rhBox) refusedMerge(ctx context.Context, mc *faninmcp.Client, tree string) {
	t := b.t
	t.Helper()
	const side = "side"
	file, head := "docs/"+rhProjectName+".md", b.git(tree, "rev-parse", "HEAD")
	b.git(tree, "branch", side, b.git(tree, "commit-tree", "-m", side, "-p", "HEAD^", "HEAD^^{tree}"))
	b.git(tree, "merge", "-q", "--no-ff", "--no-commit", side)
	b.git(tree, "rm", "-q", "-f", file)
	b.git(tree, "commit", "-q", "-m", "merge side")
	_, err := mc.Push(ctx, faninmcp.Push{Branch: b.git(tree, "branch", "--show-current")})
	if err == nil || !strings.Contains(err.Error(), "drops "+file) {
		t.Errorf("RH-22: fanin_push of a merge that drops %s = %v, want a refusal naming it", file, err)
	}
	if heads := b.git(b.origin, "for-each-ref", "--format=%(refname)", "refs/heads"); heads != "refs/heads/main" {
		t.Errorf("RH-22: origin's branches after the refused push = %q, want main only", heads)
	}
	b.git(tree, "reset", "-q", "--hard", head)
	b.git(tree, "branch", "-q", "-D", side)
}

// checkHost checks that the worktree is gone, that no credential reached the host and that fanind touched the host's
// files only over ssh.
func (b rhBox) checkHost(local *localCalls, state func() string) {
	t := b.t
	t.Helper()
	if trees := b.git(b.clone(), "worktree", "list", "--porcelain"); strings.Count(trees, "worktree ") != 1 {
		t.Errorf("worktrees left on the host:\n%s\n%s", trees, state())
	}
	if remotes := b.git(b.clone(), "remote"); remotes != "" {
		t.Errorf("the host clone has remotes %q, want none", remotes)
	}
	calls := b.records("ssh", false)
	for _, want := range []string{"git-receive-pack", "'worktree' 'add'", "'worktree' 'remove'", "git-upload-pack", "'host-probe'",
		"'check-merge'"} {
		if !slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, want) }) {
			t.Errorf("ssh calls %q lack %s", calls, want)
		}
	}
	for _, rec := range append(calls, b.records("ssh", true)...) {
		for _, bad := range []string{rhForgeAuth, token, rhForgeEnv, "credential", "GH_TOKEN", "remote.origin.url", b.origin} {
			if strings.Contains(rec, bad) {
				t.Errorf("ssh saw %q in %q", bad, rec)
			}
		}
	}
	local.mu.Lock()
	defer local.mu.Unlock()
	for _, c := range local.cmds {
		if c.Argv[0] == "ssh" {
			continue
		}
		for _, a := range append([]string{c.Dir}, c.Argv...) {
			if strings.HasPrefix(a, b.host) {
				t.Errorf("local command %q in %q names a path of the host", c.Argv, c.Dir)
			}
		}
	}
}

// TestRH39GitWorkInARemoteWorktree runs fanind's own git work of a run in a worktree on the host: its push and fetch go
// through the mirror, and a push over a newer origin branch is rejected, never forced.
// see SCENARIOS RH-39
func TestRH39GitWorkInARemoteWorktree(t *testing.T) {
	b := newRHBox(t, "https://tea.example.org", filepath.Join(t.TempDir(), "acme", rhProjectName+".git"), 7421)
	cfg, err := config.Load(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Project(rhProjectName)
	if !ok {
		t.Fatal("no project " + rhProjectName)
	}
	runner := exec.Runner{}
	fg := &forges{runner: runner, mirrorDir: func(p config.Project) string {
		return mirror.Path(filepath.Join(b.dir, StateDir), cfg.HostOf(p), p.Name)
	}}
	fg.feed = newMirrorFeed(cfg, runner, fg.mirrorDir)
	if err := fg.feed.Feed(t.Context(), p, p.Base); err != nil {
		t.Fatal(err)
	}
	const branch = "feat/1-x"
	tree := b.clone() + "-1-x"
	b.git(b.clone(), "worktree", "add", "-q", "-b", branch, tree, "origin/main")
	owner := func(_ context.Context, dir string) (config.Project, bool, error) { return p, dir == tree, nil }
	work := sched.GitBranchWork{Runner: hostGit{local: runner, live: cfg, owner: owner, hosts: hostRunners(cfg, runner),
		delivery: pushDelivery(cfg, nil, fg)}}

	b.git(tree, "commit", "-q", "--allow-empty", "-m", "feat: one")
	head, pushed, err := work.PushUnpushed(t.Context(), tree, branch)
	if err != nil || !pushed || head != b.git(b.origin, "rev-parse", branch) {
		t.Fatalf("PushUnpushed = %q %t %v, want origin's new head", head, pushed, err)
	}
	if _, pushed, err := work.PushUnpushed(t.Context(), tree, branch); err != nil || pushed {
		t.Errorf("second PushUnpushed = %t %v, want nothing left to push", pushed, err)
	}
	if got, err := work.RemoteHead(t.Context(), tree, branch); err != nil || got != head {
		t.Errorf("RemoteHead = %q %v, want %q", got, err, head)
	}
	if ok, err := work.ContainsBase(t.Context(), p, tree, branch); err != nil || !ok {
		t.Errorf("ContainsBase = %t %v, want true", ok, err)
	}
	if ok, err := work.OnlyMerges(t.Context(), p, tree, "origin/main", head); err != nil || ok {
		t.Errorf("OnlyMerges = %t %v, want false for a commit of the branch's own", ok, err)
	}

	b.git(b.origin, "update-ref", "refs/heads/"+branch, b.git(b.origin, "commit-tree", "-m", "other", "-p", head, head+"^{tree}"))
	b.git(tree, "commit", "-q", "--allow-empty", "-m", "feat: two")
	if _, _, err := work.PushUnpushed(t.Context(), tree, branch); !errors.Is(err, sched.ErrPushRejected) {
		t.Errorf("PushUnpushed over a newer origin = %v, want ErrPushRejected", err)
	}
}

// countingDeliverer answers a PR and counts the pushes that passed the guard.
type countingDeliverer struct{ calls int }

func (d *countingDeliverer) Deliver(context.Context, sched.PushRequest) (faninmcp.PushAnswer, error) {
	d.calls++
	return faninmcp.PushAnswer{PR: rhPR, URL: "https://hub.example.org/pull/7"}, nil
}

// TestRH22RemotePushOfABrokenOrderIsRefused pushes a source commit without a test first from a worktree on the host, and
// again with the test before it: only the second push reaches the delivery.
// see SCENARIOS RH-22
func TestRH22RemotePushOfABrokenOrderIsRefused(t *testing.T) {
	const branch, hub = "feat/1-x", "hub"
	b := newRHBox(t, "https://tea.example.org", filepath.Join(t.TempDir(), "acme", rhProjectName+".git"), 7421)
	cfg, err := config.Load(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cfg.Projects, func(p config.Project) bool { return p.Name == rhProjectName })
	if i < 0 {
		t.Fatal("no project " + rhProjectName)
	}
	cfg.Projects[i].Forge = hub // only a GitHub project's review states the order
	cfg.Forges[hub] = config.Forge{Kind: config.ForgeGitHub}
	p, runner := cfg.Projects[i], exec.Runner{}
	fg := &forges{runner: runner, mirrorDir: func(p config.Project) string {
		return mirror.Path(filepath.Join(b.dir, StateDir), cfg.HostOf(p), p.Name)
	}}
	fg.feed = newMirrorFeed(cfg, runner, fg.mirrorDir)
	if err := fg.feed.Feed(t.Context(), p, p.Base); err != nil {
		t.Fatal(err)
	}
	tree := b.clone() + "-1-x"
	b.git(b.clone(), "worktree", "add", "-q", "-b", branch, tree, "origin/main")

	owner := func(_ context.Context, dir string) (config.Project, bool, error) { return p, dir == tree, nil }
	delivered := &countingDeliverer{}
	pusher, err := sched.NewPusher(sched.PusherDeps{
		Runs:   rhRuns{branch: branch},
		Config: cfg, Deliverer: delivered, Heads: sched.GitBranchWork{Runner: runner}, HostHeads: pushHeads(cfg, runner),
		Worktree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return tree, true, nil
		},
		Store: storetest.Open(t, clock.NewManual(t0)), Log: slog.New(slog.DiscardHandler),
		Guard: pushGuard{live: cfg, runner: hostGit{local: runner, live: cfg, owner: owner, hosts: hostRunners(cfg, runner)}, verify: thVerify{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	push := func() error {
		_, err := pusher.Push(t.Context(), "r1", "run-token", faninmcp.Push{Branch: branch})
		return err
	}
	commit := func(file, body, subject string) string {
		b.write(filepath.Join(tree, "x", file), body, 0o600)
		b.git(tree, "add", ".")
		b.git(tree, "commit", "-q", "-m", subject)
		return b.git(tree, "rev-parse", "HEAD")
	}
	const source, test = "package x\n\nfunc A() int { return 1 }\n", "package x\n\nvar _ = A()\n"
	sha := commit("x.go", source, "feat: x")
	commit("x_test.go", test, "test: x")
	err = push()
	if !errors.Is(err, faninmcp.ErrPushRefused) || !strings.Contains(err.Error(), sha[:12]) || !strings.Contains(err.Error(), "x/x.go") {
		t.Errorf("RH-22: push of a broken order = %v, want a refusal naming %s and its file", err, sha[:12])
	}
	if delivered.calls != 0 {
		t.Errorf("RH-22: the refused push was delivered %d times", delivered.calls)
	}

	b.git(tree, "reset", "-q", "--hard", "origin/main")
	commit("x_test.go", test, "test: x")
	commit("x.go", source, "feat: x")
	if err := push(); err != nil || delivered.calls != 1 {
		t.Errorf("RH-22: push of the reordered commits = %v after %d deliveries, want one", err, delivered.calls)
	}
	if calls := b.records("ssh", false); !slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "'--first-parent'") }) {
		t.Errorf("RH-22: ssh calls %q never read the history on the host", calls)
	}
}

// rhRuns is a run of the remote project on branch.
type rhRuns struct{ branch string }

func (r rhRuns) Current(context.Context, model.RunID, string) (model.Run, model.Task, error) {
	return model.Run{ID: "r1", TaskID: "t1", Branch: r.branch}, model.Task{ID: "t1", Project: rhProjectName, Host: rhHostName}, nil
}

// TestRH38HeadlessRunsSeeOriginsCurrentBase lets origin move after the mirror's clone: a run reads the new file in the
// directory it is given, and the plan's path check lists it.
// see SCENARIOS RH-38
func TestRH38HeadlessRunsSeeOriginsCurrentBase(t *testing.T) {
	b := newRHBox(t, "https://tea.example.org", filepath.Join(t.TempDir(), "acme", rhProjectName+".git"), 7421)
	cfg, err := config.Load(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), "work")
	b.git(b.dir, "clone", "-q", b.origin, work)
	b.write(filepath.Join(work, hgTodo), "- [ ] A-1 next\n", 0o600)
	b.git(work, "add", ".")
	b.git(work, "commit", "-q", "-m", "docs: todo")
	b.git(work, "push", "-q", "origin", "HEAD:refs/heads/main")

	runner := exec.Runner{}
	fg := &forges{runner: runner, mirrorDir: func(p config.Project) string {
		return mirror.Path(filepath.Join(b.dir, StateDir), cfg.HostOf(p), p.Name)
	}}
	c := controlDirs{live: cfg, bases: newBaseTrees(fg, runner, slog.New(slog.DiscardHandler))}
	probe := &dirProbe{}
	if _, err := (controlPicker{Picker: probe, dirs: c}).Pick(t.Context(), pick.Request{Project: rhProjectName, Dir: b.clone()}); err != nil {
		t.Fatal(err)
	}
	if len(probe.todos) != 1 || !strings.Contains(probe.todos[0], "A-1") {
		t.Errorf("todo read by the picker = %q, want origin's new one", probe.todos)
	}
	lister := planLister{repo: plan.GitRepo{Runner: runner}}
	if _, err := (controlPlanner{Planner: &lister, dirs: c}).Plan(t.Context(), plan.Request{Project: rhProjectName, Dir: b.clone(), Base: "main"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(lister.files, hgTodo) {
		t.Errorf("files of the plan's base = %q, want origin's new %s", lister.files, hgTodo)
	}
	p, _ := cfg.Project(rhProjectName)
	if trees := b.git(fg.mirrorDir(p), "worktree", "list", "--porcelain"); strings.Count(trees, "worktree ") != 1 {
		t.Errorf("checkouts left in the mirror:\n%s", trees)
	}
}

// planLister is a planner that lists its base the way the scope path check does.
type planLister struct {
	sched.Planner
	repo  plan.GitRepo
	files []string
}

func (l *planLister) Plan(ctx context.Context, r plan.Request) (res plan.Result, err error) {
	l.files, err = l.repo.Files(ctx, r.Dir, r.Base)
	return res, err
}
