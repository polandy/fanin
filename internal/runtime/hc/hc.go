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

// The hc program and the words the adapter sends it.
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
	DefaultResumeEnters      = 2
	DefaultResumeGrace       = 120 * time.Second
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
	ResumeEnters  int
	ResumeGrace   time.Duration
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
		ResumeEnters:      DefaultResumeEnters,
		ResumeGrace:       DefaultResumeGrace,
	}
}

// Runtime speaks hc's JSON-RPC API over `hc connect` processes started by a runtime.Dialer: one shared process for
// every call, and one per observed terminal for its events.
type Runtime struct {
	dialer runtime.Dialer
	clock  clock.Clock
	logger *slog.Logger
	cfg    Config
	mu     sync.Mutex
	// prompted is when fanin last sent each terminal input, keyed by address.
	prompted map[string]time.Time
	connMu   sync.Mutex
	// sess is the shared call session; nil until the first call or after its process ended.
	sess *session
}

var _ runtime.WorkerRuntime = (*Runtime)(nil)

// New returns an hc runtime.
func New(dialer runtime.Dialer, clk clock.Clock, logger *slog.Logger, cfg Config) *Runtime {
	return &Runtime{dialer: dialer, clock: clk, logger: logger, cfg: cfg, prompted: map[string]time.Time{}}
}

// hcKind returns the kind of hc's error answer in err; empty when err carries none.
func hcKind(err error) string {
	var re *Error
	if !errors.As(err, &re) {
		return ""
	}
	return re.Kind
}

func (r *Runtime) wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("hc: waiting %s: %w", d, ctx.Err())
	case <-r.clock.After(d):
		return nil
	}
}

type readParams struct {
	Terminal string `json:"terminal"`
	Lines    int    `json:"lines"`
}

type readResult struct {
	Text string `json:"text"`
}

// readScreen returns the screen and lines of history above it.
func (r *Runtime) readScreen(ctx context.Context, addr string, lines int) (string, error) {
	var res readResult
	if err := r.call(ctx, methodRead, readParams{Terminal: addr, Lines: lines}, &res); err != nil {
		return "", fmt.Errorf("cannot read terminal %s: %w", addr, err)
	}
	return res.Text, nil
}

// notePrompt records that fanin just sent input to h's terminal.
func (r *Runtime) notePrompt(h runtime.RunHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompted[h.Pane] = r.clock.Now()
}

// forget drops h's terminal from the prompt record once it is removed.
func (r *Runtime) forget(h runtime.RunHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.prompted, h.Pane)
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
	s := strings.TrimSpace(string(out))
	if len(s) > AnswerTail {
		s = s[:AnswerTail]
	}
	return s
}
