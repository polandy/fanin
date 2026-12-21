// Package hc is the WorkerRuntime adapter that runs workers in hc terminals (concept D2, docs/dev/spec/runtime-hc.md).
package hc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
)

// The hc program and the words of its command line.
const (
	Program = "hc"
	// LocalHost is the hosts.yaml name of this host; it and an empty host run without --on.
	LocalHost = "local"
	KeyEnter  = "enter"
	// InputLines, TrustDialogLines and ScreenLines are how many screen lines the input box, start and observe reads take.
	InputLines       = 6
	TrustDialogLines = 30
	ScreenLines      = 200
	// AnswerTail caps how much of an odd hc answer an error quotes.
	AnswerTail    = 200
	permissionArg = "auto"
)

// The labels every fanin terminal carries.
const (
	LabelTask    = "fanin.task"
	LabelRun     = "fanin.run"
	LabelProject = "fanin.project"
)

// The terminal states hc reports.
const (
	StateLive     = "live"
	StateFinished = "finished"
)

// The error kinds of hc's {error: {kind}} answer that the adapter tells apart.
const (
	kindNotFound        = "not_found"
	kindBlocked         = "blocked"
	kindFinished        = "finished"
	kindCancelled       = "cancelled"
	kindStatusMismatch  = "status_mismatch"
	kindNameTaken       = "name_taken"
	kindInvalidParams   = "invalid_params"
	kindInvalidTemplate = "invalid_template"
	kindConfig          = "config"
	kindMachineUnknown  = "machine_unknown"
	// kindMachineOffline is a machine hc cannot reach now; its terminals' state is unknown, not finished.
	kindMachineOffline = "machine_offline"
	// kindUnreachable is hc's machine line state of the same name.
	kindUnreachable = "unreachable"
)

// The limits of SCENARIOS SP-2, SP-6, AW-3 to AW-8 and HC-3 to HC-15.
const (
	DefaultStartTries        = 8
	DefaultStartInterval     = 120 * time.Second
	DefaultReadyWindow       = 120 * time.Second
	DefaultWorkChecks        = 10
	DefaultWorkCheckInterval = 3 * time.Second
	DefaultHeartbeat         = 15 * time.Second
	DefaultHeartbeatMiss     = 45 * time.Second
	DefaultReadRetries       = 3
	DefaultReadRetryInterval = 30 * time.Second
	DefaultStallSlice        = 300 * time.Second
	DefaultStallSlices       = 3
	DefaultBGShellWindow     = 20 * time.Minute
	DefaultMaxBGWaits        = 50
	DefaultUnsentEnters      = 2
	DefaultSubmitGrace       = 120 * time.Second
)

// Config holds the adapter's limits; DefaultConfig gives the scenario values.
type Config struct {
	StartTries        int
	StartInterval     time.Duration
	ReadyWindow       time.Duration
	WorkChecks        int
	WorkCheckInterval time.Duration
	// Heartbeat is hc's heartbeat period; Observe measures stall and footer windows in heartbeats.
	Heartbeat         time.Duration
	HeartbeatMiss     time.Duration
	ReadRetries       int
	ReadRetryInterval time.Duration
	// StallSlice times StallSlices without a status, title or turn line is a quiet stall; MaxBGWaits slices cap a
	// live footer's hold.
	StallSlice    time.Duration
	StallSlices   int
	BGShellWindow time.Duration
	MaxBGWaits    int
	// UnsentEnters Enters follow each fanin text left in the input box; SubmitGrace waits for work after one.
	UnsentEnters int
	SubmitGrace  time.Duration
	// Acks reads the run's beats; nil checks no acknowledgement. AckWait is the window per paste and re-send (AW-62).
	Acks    runtime.Acks
	AckWait time.Duration
	// LocalRunDir is the control host's run directory root; a remote RunSpec naming a path under it is refused (RH-16).
	LocalRunDir string
}

// DefaultConfig returns the limits of docs/dev/spec/runtime-hc.md, Limits.
func DefaultConfig() Config {
	return Config{
		StartTries:        DefaultStartTries,
		StartInterval:     DefaultStartInterval,
		ReadyWindow:       DefaultReadyWindow,
		WorkChecks:        DefaultWorkChecks,
		WorkCheckInterval: DefaultWorkCheckInterval,
		Heartbeat:         DefaultHeartbeat,
		HeartbeatMiss:     DefaultHeartbeatMiss,
		ReadRetries:       DefaultReadRetries,
		ReadRetryInterval: DefaultReadRetryInterval,
		StallSlice:        DefaultStallSlice,
		StallSlices:       DefaultStallSlices,
		BGShellWindow:     DefaultBGShellWindow,
		MaxBGWaits:        DefaultMaxBGWaits,
		UnsentEnters:      DefaultUnsentEnters,
		SubmitGrace:       DefaultSubmitGrace,
		AckWait:           runtime.DefaultAckWait,
	}
}

// Runtime drives hc through a runtime.Runner and reads its event stream through a runtime.Streamer.
type Runtime struct {
	runner   runtime.Runner
	streamer runtime.Streamer
	clock    clock.Clock
	logger   *slog.Logger
	cfg      Config
	mu       sync.Mutex
	// prompted is when fanin last sent each terminal input, keyed by address; inputs counts those inputs.
	prompted map[string]time.Time
	inputs   map[string]int
	// sent is the text fanin last pasted into each terminal, keyed by address (AW-48); pastes counts the pastes and
	// pastedAt is when the last one went out (AW-62).
	sent     map[string]string
	pastes   map[string]int
	pastedAt map[string]time.Time
}

var _ runtime.WorkerRuntime = (*Runtime)(nil)

// New returns an hc runtime.
func New(runner runtime.Runner, streamer runtime.Streamer, clk clock.Clock, logger *slog.Logger, cfg Config) *Runtime {
	return &Runtime{runner: runner, streamer: streamer, clock: clk, logger: logger, cfg: cfg, prompted: map[string]time.Time{},
		inputs: map[string]int{}, sent: map[string]string{}, pastes: map[string]int{}, pastedAt: map[string]time.Time{}}
}

// hc runs one hc command and returns its stdout.
func (r *Runtime) hc(ctx context.Context, args ...string) ([]byte, error) {
	res, err := r.runner.Run(ctx, runtime.Cmd{Argv: append([]string{Program}, args...), Timeout: runtime.PaneTimeout})
	if err != nil {
		return nil, fmt.Errorf("hc %s: %w", args[0], err)
	}
	return res.Stdout, nil
}

// machineOffline reports whether err is hc saying the terminal's machine cannot be reached.
func machineOffline(err error) bool {
	k := hcKind(err)
	return k == kindMachineOffline || k == kindUnreachable
}

// qualify gives a remote run's address its machine: hc answers `<host>/t7`, and a bare `t7` would name a terminal
// of the control host.
func qualify(host, addr string) string {
	if remote(host) && addr != "" && !strings.Contains(addr, "/") {
		return host + "/" + addr
	}
	return addr
}

// hcKind returns the kind of hc's error answer in err; empty when err carries none.
func hcKind(err error) string {
	var ee *runtime.ExitError
	if !errors.As(err, &ee) {
		return ""
	}
	var answer struct {
		Error struct {
			Kind string `json:"kind"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(ee.StderrTail), &answer) != nil {
		return ""
	}
	return answer.Error.Kind
}

func (r *Runtime) wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("hc: waiting %s: %w", d, ctx.Err())
	case <-r.clock.After(d):
		return nil
	}
}

// readScreen returns the last lines of the terminal's screen.
func (r *Runtime) readScreen(ctx context.Context, addr string, lines int) (string, error) {
	out, err := r.hc(ctx, "read", "--lines", fmt.Sprint(lines), addr)
	if err != nil {
		return "", fmt.Errorf("cannot read terminal %s: %w", addr, err)
	}
	return string(out), nil
}

// notePrompt records that fanin just sent input to h's terminal.
func (r *Runtime) notePrompt(h runtime.RunHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompted[h.Pane] = r.clock.Now()
	r.inputs[h.Pane]++
}

// inputCount is how many inputs fanin has sent h's terminal.
func (r *Runtime) inputCount(h runtime.RunHandle) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inputs[h.Pane]
}

// forget drops h's terminal from the prompt record once it is removed.
func (r *Runtime) forget(h runtime.RunHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.prompted, h.Pane)
	delete(r.inputs, h.Pane)
	delete(r.sent, h.Pane)
	delete(r.pastes, h.Pane)
	delete(r.pastedAt, h.Pane)
}

// noteSent records text as the last text fanin pasted into h's terminal.
func (r *Runtime) noteSent(h runtime.RunHandle, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent[h.Pane] = text
	r.pastes[h.Pane]++
	r.pastedAt[h.Pane] = r.clock.Now()
}

// pasted is how many texts fanin has pasted into h's terminal and when the last one went out.
func (r *Runtime) pasted(h runtime.RunHandle) (int, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pastes[h.Pane], r.pastedAt[h.Pane]
}

// lastSent is the text fanin last pasted into h's terminal, or "" when none since fanind started.
func (r *Runtime) lastSent(h runtime.RunHandle) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sent[h.Pane]
}

// promptedSince reports whether fanin sent h's terminal input at or after t.
func (r *Runtime) promptedSince(h runtime.RunHandle, t time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.prompted[h.Pane]
	return ok && !at.Before(t)
}

func decode(out []byte, v any) error {
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("%w: %s: %w", runtime.ErrOddAnswer, tail(out), err)
	}
	return nil
}

func tail(out []byte) string {
	return runtime.CutHead(strings.TrimSpace(string(out)), AnswerTail)
}

// Screen reads the run's terminal with the observe probe's read; nothing is kept (SCENARIOS AC-20).
func (r *Runtime) Screen(ctx context.Context, h runtime.RunHandle) (string, error) {
	if h.Pane == "" {
		return "", fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; the run has no terminal to read", runtime.ErrInvalidSpec, h.Agent)
	}
	return r.readScreen(ctx, h.Pane, ScreenLines)
}
