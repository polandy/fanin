package explore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	rtest "github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	proj    = "shop"
	baseURL = "http://127.0.0.1:4100"
)

var (
	t0      = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	launch  = []string{"scripts/explore-up.sh"}
	cleanup = []string{"scripts/explore-down.sh"}
	traceJS = `{"type":"step","n":1}
{"type":"violation","property":"no-errors","message":"HTTP 500 for order 1234","url":"http://127.0.0.1:4100/orders/1234?x=1"}
`
)

type rig struct {
	r    *Runner
	rec  *rtest.RecordingRunner
	st   *store.Store
	clk  *clock.Manual
	tgt  Target
	root string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	rec := rtest.NewRecordingRunner(t)
	root := t.TempDir()
	return &rig{rec: rec, st: st, clk: clk, root: root,
		r: &Runner{Runner: rec, Store: st, Clock: clk, Locks: &HostLocks{}, ArtifactRoot: root},
		tgt: Target{Project: proj, Host: "local", Dir: t.TempDir(), Explore: config.Explore{
			Tool: config.ExploreToolBombadil, Specs: []string{"explore/login.ts"}, TimeLimit: config.Duration(20 * time.Minute),
			Launch: launch, Cleanup: cleanup, LaunchTimeout: config.Duration(5 * time.Minute),
			DenyURLs: []string{`^https://shop\.example\.com`}, KeepDays: 30, KeepBytes: "2GiB"}}}
}

func (g *rig) tool() []string {
	return ToolArgv(g.tgt.Explore, baseURL, filepath.Join(g.root, proj, ".run-1.tmp", traceFile))
}

func (g *rig) expectLaunch(out string) {
	g.rec.Expect(launch, rtest.Reply{Stdout: out})
}

func (g *rig) lastRun(t *testing.T) store.ExploreRun {
	t.Helper()
	run, err := g.st.LastExploreRun(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (g *rig) findings(t *testing.T) []store.ExploreFinding {
	t.Helper()
	fs, err := g.st.ListFindings(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

// cleanupCalls returns the env of every cleanup call.
func cleanupEnvs(g *rig) [][]string {
	var out [][]string
	for _, c := range g.rec.Calls() {
		if slices.Equal(c.Argv, cleanup) {
			out = append(out, c.Env)
		}
	}
	return out
}

func (g *rig) run(t *testing.T) Outcome {
	t.Helper()
	out, err := g.r.Run(context.Background(), g.tgt)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	g.rec.Done()
	return out
}

func wantCleanup(t *testing.T, g *rig, url string) {
	t.Helper()
	envs := cleanupEnvs(g)
	if len(envs) != 1 || !slices.Contains(envs[0], URLEnv+"="+url) {
		t.Fatalf("cleanup calls env = %q, want one call with %s=%q", envs, URLEnv, url)
	}
}

// TestRunCleanRunEX5 covers a finished run without violation: no finding, cleanup once with the URL (see SCENARIOS EX-5).
func TestRunCleanRunEX5(t *testing.T) {
	g := newRig(t)
	g.expectLaunch(baseURL + "\n")
	g.rec.Expect(g.tool(), rtest.Reply{})
	g.rec.Expect(cleanup, rtest.Reply{})
	out := g.run(t)
	if out.Status != store.ExploreRunFinished || out.Err != nil || out.Reason != ReasonCompleted {
		t.Fatalf("outcome = %+v, want finished/completed", out)
	}
	wantCleanup(t, g, baseURL)
	if fs := g.findings(t); len(fs) != 0 {
		t.Fatalf("findings = %v, want none", fs)
	}
	if _, err := os.Stat(filepath.Join(g.root, proj, ".run-1.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("run directory of a run without finding still there: %v", err)
	}
}

// TestRunViolationRecordsFindingEX10 covers exit 2: one finding with fingerprint, kept atomically under run-<id> (see SCENARIOS EX-10).
func TestRunViolationRecordsFindingEX10(t *testing.T) {
	g := newRig(t)
	trace := filepath.Join(g.root, proj, ".run-1.tmp", traceFile)
	g.expectLaunch(baseURL + "\n")
	g.rec.Expect(g.tool(), rtest.Reply{ExitCode: ExitViolation})
	g.rec.Expect(cleanup, rtest.Reply{})
	g.rec.Expect([]string{"bombadil", "trace", trace, "--json"}, rtest.Reply{Stdout: traceJS})
	g.rec.Expect([]string{"bombadil", "trace", trace, "--screenshots", filepath.Join(g.root, proj, ".run-1.tmp", shotsDir)},
		rtest.Reply{})
	out := g.run(t)
	if out.Status != store.ExploreRunFinished || out.Reason != ReasonViolation || out.New != 1 {
		t.Fatalf("outcome = %+v, want finished/violation with 1 new finding", out)
	}
	fs := g.findings(t)
	if len(fs) != 1 {
		t.Fatalf("findings = %v, want 1", fs)
	}
	f := fs[0]
	want := Fingerprint(config.ExploreToolBombadil, "no-errors", "HTTP 500 for order 1234", "http://x/orders/1234?x=1")
	if f.Fingerprint != want || f.Property != "no-errors" || f.Status != store.FindingNew || f.RunID != out.RunID {
		t.Fatalf("finding = %+v, want fingerprint %s property no-errors new", f, want)
	}
	final := filepath.Join(g.root, proj, "run-1")
	if f.TracePath != filepath.Join(final, traceFile) || !strings.Contains(f.ReproCmd, "--reproduce="+f.TracePath) {
		t.Fatalf("trace %q repro %q, want the final run directory", f.TracePath, f.ReproCmd)
	}
	if _, err := os.Stat(final); err != nil {
		t.Fatalf("final run directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(g.root, proj, ".run-1.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary run directory left: %v", err)
	}
	wantCleanup(t, g, baseURL)
}

// TestRunDedupeKeepsOneFinding covers a second run seeing the same violation: seen_count 2, no new directory.
func TestRunDedupeKeepsOneFinding(t *testing.T) {
	g := newRig(t)
	for i := 1; i <= 2; i++ {
		tmp := filepath.Join(g.root, proj, ".run-"+string(rune('0'+i))+".tmp")
		trace := filepath.Join(tmp, traceFile)
		g.expectLaunch(baseURL)
		g.rec.Expect(ToolArgv(g.tgt.Explore, baseURL, trace), rtest.Reply{ExitCode: ExitViolation})
		g.rec.Expect(cleanup, rtest.Reply{})
		g.rec.Expect([]string{"bombadil", "trace", trace, "--json"}, rtest.Reply{Stdout: strings.ReplaceAll(traceJS, "1234", "98"+string(rune('0'+i)))})
		g.rec.Expect([]string{"bombadil", "trace", trace, "--screenshots", filepath.Join(tmp, shotsDir)}, rtest.Reply{})
		out := g.run(t)
		if wantNew := 2 - i; out.New != wantNew {
			t.Fatalf("run %d new = %d, want %d", i, out.New, wantNew)
		}
	}
	fs := g.findings(t)
	if len(fs) != 1 || fs[0].SeenCount != 2 || fs[0].LastRunID != 2 {
		t.Fatalf("findings = %+v, want one seen twice by run 2", fs)
	}
	if _, err := os.Stat(filepath.Join(g.root, proj, "run-2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("directory of a run with no new finding kept: %v", err)
	}
}

// TestRunLaunchFailsEX3 covers launch errors: the run is errored, the tool never starts, cleanup runs (see SCENARIOS EX-3).
func TestRunLaunchFailsEX3(t *testing.T) {
	cases := []struct {
		name  string
		reply rtest.Reply
	}{
		{"exit non-zero", rtest.Reply{ExitCode: 1}},
		{"no line", rtest.Reply{}},
		{"two lines", rtest.Reply{Stdout: baseURL + "\n" + baseURL + "\n"}},
		{"timeout", rtest.Reply{Err: &runtime.TimeoutError{Argv: launch, Timeout: 5 * time.Minute}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			g.rec.Expect(launch, c.reply)
			g.rec.Expect(cleanup, rtest.Reply{})
			out := g.run(t)
			if out.Status != store.ExploreRunErrored || !errors.Is(out.Err, ErrLaunch) {
				t.Fatalf("outcome = %+v, want errored with ErrLaunch", out)
			}
			wantCleanup(t, g, "")
			if got := g.lastRun(t); got.Status != store.ExploreRunErrored {
				t.Fatalf("run row = %+v, want errored", got)
			}
		})
	}
}

// TestRunProductionURLNeverStartsToolEX4 covers a refused URL: the tool never starts, cleanup gets the URL (see SCENARIOS EX-4).
func TestRunProductionURLNeverStartsToolEX4(t *testing.T) {
	cases := []struct {
		name string
		out  string
		deny []string
	}{
		{"deny pattern", "https://shop.example.com/", []string{`^https://shop\.example\.com`}},
		{"unparsable", "http://%zz", nil},
		{"no scheme", "shop.example.com", nil},
		{"file scheme", "file:///etc/passwd", nil},
		{"bad pattern", baseURL, []string{"("}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			g.tgt.Explore.DenyURLs = c.deny
			g.expectLaunch(c.out + "\n")
			g.rec.Expect(cleanup, rtest.Reply{})
			out := g.run(t)
			if out.Status != store.ExploreRunErrored || !errors.Is(out.Err, ErrProductionURL) || out.Reason != ReasonProduction {
				t.Fatalf("outcome = %+v, want errored with ErrProductionURL", out)
			}
			for _, call := range g.rec.Calls() {
				if call.Argv[0] == "bombadil" {
					t.Fatalf("tool started: %q", call.Argv)
				}
			}
			wantCleanup(t, g, c.out)
		})
	}
}

// TestRunToolFailureStillCleansUpEX5 covers a crashed tool and a timeout: errored, no finding, cleanup once (see SCENARIOS EX-5).
func TestRunToolFailureStillCleansUpEX5(t *testing.T) {
	cases := []struct {
		name   string
		reply  rtest.Reply
		reason string
	}{
		{"exit 1", rtest.Reply{ExitCode: 1, Stderr: "boom"}, ReasonTool},
		{"timeout", rtest.Reply{Err: &runtime.TimeoutError{Timeout: time.Hour}}, ReasonTimeout},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t)
			g.expectLaunch(baseURL)
			g.rec.Expect(g.tool(), c.reply)
			g.rec.Expect(cleanup, rtest.Reply{})
			out := g.run(t)
			if out.Status != store.ExploreRunErrored || out.Reason != c.reason || !errors.Is(out.Err, ErrTool) {
				t.Fatalf("outcome = %+v, want errored/%s with ErrTool", out, c.reason)
			}
			wantCleanup(t, g, baseURL)
			if fs := g.findings(t); len(fs) != 0 {
				t.Fatalf("a tool error produced findings: %v", fs)
			}
		})
	}
}

// TestRunCancelStillCleansUpEX5 covers a cancel while the tool runs: cleanup runs once on a live context (see SCENARIOS EX-5).
func TestRunCancelStillCleansUpEX5(t *testing.T) {
	g := newRig(t)
	g.expectLaunch(baseURL)
	g.rec.Expect(g.tool(), rtest.Reply{Hang: true})
	g.rec.Expect(cleanup, rtest.Reply{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	go func() {
		out, err := g.r.Run(ctx, g.tgt)
		if err != nil {
			t.Errorf("Run: %v", err)
		}
		done <- out
	}()
	<-g.rec.Hung()
	cancel()
	out := <-done
	g.rec.Done()
	if out.Status != store.ExploreRunErrored || out.Reason != ReasonCanceled {
		t.Fatalf("outcome = %+v, want errored/canceled", out)
	}
	wantCleanup(t, g, baseURL)
}

// TestRunCleanupFailureKeepsVerdictEX5 covers a failing cleanup: shown in the run row, verdict unchanged (see SCENARIOS EX-5).
func TestRunCleanupFailureKeepsVerdictEX5(t *testing.T) {
	g := newRig(t)
	g.expectLaunch(baseURL)
	g.rec.Expect(g.tool(), rtest.Reply{})
	g.rec.Expect(cleanup, rtest.Reply{ExitCode: 3})
	out := g.run(t)
	run := g.lastRun(t)
	if out.Status != store.ExploreRunFinished || run.Status != store.ExploreRunFinished ||
		!strings.Contains(run.ExitReason, "cleanup failed") {
		t.Fatalf("outcome %+v run %+v, want finished with the cleanup failure in the reason", out, run)
	}
}

// TestRunViolationWithoutTraceIsErrored covers exit 2 with an unreadable or empty trace: never a pass.
func TestRunViolationWithoutTraceIsErrored(t *testing.T) {
	for name, stdout := range map[string]string{"empty": `{"type":"step"}`, "garbage": "not json"} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			trace := filepath.Join(g.root, proj, ".run-1.tmp", traceFile)
			g.expectLaunch(baseURL)
			g.rec.Expect(g.tool(), rtest.Reply{ExitCode: ExitViolation})
			g.rec.Expect(cleanup, rtest.Reply{})
			g.rec.Expect([]string{"bombadil", "trace", trace, "--json"}, rtest.Reply{Stdout: stdout})
			out := g.run(t)
			if out.Status != store.ExploreRunErrored || !errors.Is(out.Err, ErrTool) || len(g.findings(t)) != 0 {
				t.Fatalf("outcome = %+v, want errored with ErrTool and no finding", out)
			}
		})
	}
}

// TestRunWaitsForHostLock covers the lock: a second run on the host waits, another host does not.
func TestRunLockPerHost(t *testing.T) {
	var l HostLocks
	ctx := context.Background()
	rel, err := l.Acquire(ctx, "h1")
	if err != nil {
		t.Fatal(err)
	}
	if rel2, err := l.Acquire(ctx, "h2"); err != nil {
		t.Fatalf("another host waited: %v", err)
	} else {
		rel2()
	}
	got := make(chan struct{})
	go func() {
		r, err := l.Acquire(ctx, "h1")
		if err != nil {
			t.Errorf("Acquire: %v", err)
			return
		}
		close(got)
		r()
	}()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := l.Acquire(cctx, "h1"); err == nil {
		t.Fatal("Acquire on a held lock with an ended context returned no error")
	}
	rel()
	<-got
}

// TestFingerprintEX10 covers stability across digits, ids and queries, and separation by property (see SCENARIOS EX-10).
func TestFingerprintEX10(t *testing.T) {
	a := Fingerprint("bombadil", "no-errors", "HTTP 500 for order 1234 at 2026-12-01T10:00:00Z id 3f2a9c1b7d", "http://h/o/1?q=1")
	b := Fingerprint("bombadil", "no-errors", "HTTP 500  for order 99 at 2026-12-09T11:30:00Z id aa55bb66cc", "http://other/o/777?z=9")
	if a != b {
		t.Fatalf("same bug has two fingerprints %s %s", a, b)
	}
	if c := Fingerprint("bombadil", "no-slow-pages", "HTTP 500 for order 1234", "http://h/o/1"); c == a {
		t.Fatal("two properties share a fingerprint")
	}
	if d := Fingerprint("bombadil", "no-errors", "HTTP 500 for order 1234", "http://h/p/1"); d == a {
		t.Fatal("two paths share a fingerprint")
	}
}

// TestRetention covers keep_days and keep_bytes: old directories go, the newest stays under the cap.
func TestRetention(t *testing.T) {
	g := newRig(t)
	dir := filepath.Join(g.root, proj)
	mk := func(n string, size int) string {
		d := filepath.Join(dir, n)
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, traceFile), make([]byte, size), 0o640); err != nil {
			t.Fatal(err)
		}
		return d
	}
	seen := func(fp, d string, runID int64) {
		if err := g.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, _, err := tx.UpsertExploreFinding(ctx, store.ExploreFinding{Project: proj, RunID: runID, Property: "p",
				Fingerprint: fp, TracePath: filepath.Join(d, traceFile)})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	startRuns := func(n int) {
		for range n {
			if err := g.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.StartExploreRun(ctx, store.ExploreRun{Project: proj})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	startRuns(3)
	old, mid, fresh := mk("run-1", 10), mk("run-2", 600), mk("run-3", 600)
	seen("a", old, 1)
	g.clk.Advance(40 * 24 * time.Hour)
	seen("b", mid, 2)
	g.clk.Advance(time.Hour)
	seen("c", fresh, 3)
	g.tgt.Explore.KeepBytes = "1KB"
	g.r.prune(context.Background(), g.tgt)
	for d, want := range map[string]bool{old: false, mid: false, fresh: true} {
		if _, err := os.Stat(d); (err == nil) != want {
			t.Fatalf("%s exists = %v, want %v", filepath.Base(d), err == nil, want)
		}
	}
}

// TestParseSize covers the size units and a refusal.
func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"2GiB": 2 << 30, "500MB": 500e6, "1 KiB": 1024, "7B": 7} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Fatalf("ParseSize(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	if _, err := ParseSize("lots"); err == nil {
		t.Fatal("ParseSize(lots) = nil error")
	}
}
