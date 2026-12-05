package hc_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
)

const (
	project    = "proj"
	remoteHost = "host-a"
	worktree   = "/path/to/proj-wt"
	agent      = "proj-3"
	title      = "Add the hc runtime"
	prompt     = "do the task"
	mcpFile    = "/path/to/worker-mcp.json"
	addr       = "t7"
	taskID     = "T-3"
	runID      = "T-3-run-1"
	session    = project + " · " + title + " · " + agent
	// hc's error kinds and the params keys the tests name.
	kindBlocked       = "blocked"
	kindInvalidParams = "invalid_params"
	keyTerminal       = "terminal"
	keyText           = "text"

	removed   = `{"removed":"t7"}`
	runAnswer = `{"address":"t7","state":"live","exit_code":null}`
	plainText = "some output\n❯ \n"
)

var (
	start  = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	spec   = runtime.RunSpec{TaskID: taskID, RunID: runID, Project: project, Worktree: worktree, Agent: agent,
		Title: title, Prompt: prompt, MCPConfig: mcpFile, Runtime: runtime.RuntimeHC}
	want = runtime.RunHandle{TaskID: taskID, RunID: runID, Project: project, Agent: agent, Pane: addr,
		Runtime: runtime.RuntimeHC}

	launch    = []string{"claude", "--permission-mode", "auto", "--strict-mcp-config", "--mcp-config", mcpFile, "--name", session, prompt}
	runArgv   = runCall(launch, "")
	sendArgv  = rpc("terminal.send", obj{keyTerminal: addr, keyText: prompt})
	enterArgv = keysArgv("enter")
	killArgv  = rpc("terminal.kill", obj{keyTerminal: addr})
	rmArgv    = rpc("terminal.rm", obj{keyTerminal: addr})
)

// runCall is the terminal.run of spec with argv, on host on when it is not empty.
func runCall(argv []string, on string) []string {
	p := obj{"argv": argv, "cwd": worktree, "name": agent, "no_notify": true, "no_parent": true,
		"labels": obj{"fanin.task": taskID, "fanin.run": runID, "fanin.project": project}}
	if on != "" {
		p["on"] = on
	}
	return rpc("terminal.run", p)
}

func readArgv(n int) []string { return rpc("terminal.read", obj{keyTerminal: addr, "lines": n}) }

func getArgv(name string) []string { return rpc("terminal.get", obj{keyTerminal: name}) }

func keysArgv(keys ...string) []string {
	return rpc("terminal.keys", obj{keyTerminal: addr, "keys": keys})
}

// idleRead is the screen read before a send; the fake screen shows an idle terminal.
func idleRead() testutil.Reply { return testutil.Reply{Stdout: "idle"} }

// hcErr is hc's error answer on stderr.
func hcErr(kind string, code int) testutil.Reply {
	return testutil.Reply{ExitCode: code, Stderr: fmt.Sprintf(`{"error":{"kind":%q,"message":"%s happened","hint":"fix it"}}`, kind, kind)}
}

// snapshot is the first events line for terminal addr; status is the root record's JSON or empty for no report.
func snapshot(seq int, state, status string) string {
	reported := status != ""
	if status == "" {
		status = "{}"
	}
	return fmt.Sprintf(`{"channel":null,"seq":%d,"terminals":[{"address":%q,"state":%q,"exit_code":null,"reported":%t,`+
		`"status":%s,"labels":{"fanin.run":%q},"turn":1}]}`, seq, addr, state, reported, status, runID)
}

// statusLine is a status event; records is the child records' JSON object.
func statusLine(seq int, status, records string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"event","params":{"data":{"records":%s,"reported":true,"status":%s},`+
		`"seq":%d,"terminal":%q,"type":"status"}}`, records, status, seq, addr)
}

// eventLine is an event of type typ with data.
func eventLine(seq int, typ, data string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"event","params":{"data":%s,"seq":%d,"terminal":%q,"type":%q}}`,
		data, seq, addr, typ)
}

func heartbeat(seq int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":%d}}`, seq)
}

func root(state string) string { return fmt.Sprintf(`{"app":"claude-code","state":%q}`, state) }

func blockedRoot(kind, msg string) string {
	return fmt.Sprintf(`{"app":"claude-code","state":"blocked","kind":%q,"msg":%q}`, kind, msg)
}

const (
	noRecords  = `{}`
	oneRecord  = `{"a1":{"app":"claude-code","state":"working"}}`
	workingRun = `{"app":"claude-code","state":"working"}`
)

// signalClock is a Manual clock that reports every wait it is asked for.
type signalClock struct {
	*clock.Manual
	waits chan time.Duration
}

func (c *signalClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.waits <- d
	return ch
}

// stream is one events.subscribe on the fake core; the test sends its lines and closes lines.
type stream struct {
	terminal string
	lines    chan string
	// sent signals that the adapter took a line, so the test moves the clock only after.
	sent   chan struct{}
	answer chan error
}

// send hands line to the adapter and returns once it has taken it.
func (s *stream) send(line string) {
	s.lines <- line
	<-s.sent
}

type fixture struct {
	runner *testutil.RecordingRunner
	clock  *signalClock
	core   *fakeCore
	rt     *hc.Runtime
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, hc.DefaultConfig())
}

func newFixtureWith(t *testing.T, cfg hc.Config) *fixture {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	core := &fakeCore{runner: r, opens: make(chan *stream)}
	rt := hc.New(core, clk, logger, cfg)
	t.Cleanup(func() { rt.Close(context.Background()) })
	return &fixture{runner: r, clock: clk, core: core, rt: rt}
}

// open takes the next subscription, checks it follows addr and lets it open.
func (f *fixture) open(t *testing.T) *stream {
	t.Helper()
	return f.openAt(t, addr)
}

// openAt takes the next subscription, checks it follows terminal and lets it open.
func (f *fixture) openAt(t *testing.T, terminal string) *stream {
	t.Helper()
	s := <-f.core.opens
	if s.terminal != terminal {
		t.Errorf("subscribed terminal = %q, want %q", s.terminal, terminal)
	}
	s.answer <- nil
	return s
}

// refuse takes the next subscription and fails it with err, then the wait of d the adapter arms meanwhile.
func (f *fixture) refuse(t *testing.T, err error, d time.Duration) {
	t.Helper()
	s := <-f.core.opens
	s.answer <- err
	f.wait(t, d)
}

// wait takes the next clock wait and checks it is d; it does not advance the clock.
func (f *fixture) wait(t *testing.T, d time.Duration) {
	t.Helper()
	if got := <-f.clock.waits; got != d {
		t.Errorf("wait = %s, want %s", got, d)
	}
}

// waitAndPass takes the next clock wait, checks it is d and advances the clock by d.
func (f *fixture) waitAndPass(t *testing.T, d time.Duration) {
	t.Helper()
	f.wait(t, d)
	f.clock.Advance(d)
}

type started struct {
	handle runtime.RunHandle
	err    error
}

// startAsync runs Start in the background; the test drives the runner, core and clock meanwhile.
func (f *fixture) startAsync(s runtime.RunSpec) <-chan started {
	done := make(chan started, 1)
	safego.Go(context.Background(), logger, func(ctx context.Context) {
		h, err := f.rt.Start(ctx, s)
		done <- started{h, err}
	})
	return done
}

func mustContain(t *testing.T, err error, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if err == nil || !strings.Contains(err.Error(), p) {
			t.Errorf("error %v does not name %q", err, p)
		}
	}
}
