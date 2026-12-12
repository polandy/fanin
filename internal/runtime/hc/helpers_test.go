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

	label     = "--label"
	removed   = `{"removed":true}`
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

	launch  = []string{"claude", "--permission-mode", "auto", "--strict-mcp-config", "--mcp-config", mcpFile, "--name", session, prompt}
	runArgv = hcv(append([]string{"run", "--bg", "--json", "--no-parent", "--no-notify", "--name", agent, "--cwd", worktree,
		label, "fanin.task=" + taskID, label, "fanin.run=" + runID, label, "fanin.project=" + project, "--"}, launch...)...)
	eventsArgv = hcv("events", "--json", "--terminal", addr)
	sendArgv   = hcv("send", "--json", addr, prompt)
	enterArgv  = hcv("keys", "--json", addr, "enter")
	killArgv   = hcv("kill", "--json", addr)
	rmArgv     = hcv("rm", "--json", addr)
)

func hcv(args ...string) []string { return append([]string{hc.Program}, args...) }

func readArgv(n int) []string { return hcv("read", "--lines", fmt.Sprint(n), addr) }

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
	// sentReply, enterWorking and enterIdle are hc's answers to a send and to an Enter that does or does not start a turn.
	sentReply    = `{"started":true}`
	enterWorking = `{"status":"working","turn":2}`
	enterIdle    = `{"status":"idle","turn":1}`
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

// stream is one open of the fake streamer; the test writes its lines and closes it.
type stream struct {
	cmd    runtime.Cmd
	lines  chan string
	answer chan error
}

// fakeStreamer hands every Stream call to the test, which answers it with open or refuse.
type fakeStreamer struct {
	opens chan *stream
}

func (f *fakeStreamer) Stream(ctx context.Context, cmd runtime.Cmd) (<-chan string, error) {
	s := &stream{cmd: cmd, lines: make(chan string), answer: make(chan error)}
	select {
	case f.opens <- s:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := <-s.answer; err != nil {
		return nil, err
	}
	return s.lines, nil
}

type fixture struct {
	runner   *testutil.RecordingRunner
	clock    *signalClock
	streamer *fakeStreamer
	rt       *hc.Runtime
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, hc.DefaultConfig())
}

func newFixtureWith(t *testing.T, cfg hc.Config) *fixture {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	st := &fakeStreamer{opens: make(chan *stream)}
	return &fixture{runner: r, clock: clk, streamer: st, rt: hc.New(r, st, clk, logger, cfg)}
}

// open takes the next Stream call, checks its argv and lets it open.
func (f *fixture) open(t *testing.T) *stream {
	t.Helper()
	s := <-f.streamer.opens
	if got, want := strings.Join(s.cmd.Argv, " "), strings.Join(eventsArgv, " "); got != want {
		t.Errorf("stream argv = %q, want %q", got, want)
	}
	s.answer <- nil
	return s
}

// refuse takes the next Stream call and fails it with err.
func (f *fixture) refuse(err error) {
	s := <-f.streamer.opens
	s.answer <- err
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

// startAsync runs Start in the background; the test drives the runner, streamer and clock meanwhile.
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
