// Package explore runs a project's scheduled exploration: launch a fresh instance, fuzz it, always clean up and
// record the run and its findings (docs/dev/spec/explore.md).
package explore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ToolVersion is the pinned Bombadil version of the pilot.
	ToolVersion = "0.8.1"
	// toolBin is the Bombadil program on the host's PATH.
	toolBin = "bombadil"
	// ExitViolation is the tool's exit code for a property violation; any other non-zero code is a tool error.
	ExitViolation = 2
	// ToolGrace is added to time_limit as the hard kill limit of the tool process.
	ToolGrace = 2 * time.Minute
	// CleanupTimeout bounds explore.cleanup.
	CleanupTimeout = 5 * time.Minute
	// URLEnv carries the launch URL to cleanup.
	URLEnv = "FANIN_EXPLORE_URL"
	// traceFile and shotsDir are names inside a run directory.
	traceFile = "trace.bin"
	shotsDir  = "screenshots"
	// violationType is the type of a violation line in `bombadil trace --json`.
	violationType = "violation"
)

// Exit reasons of a run row.
const (
	ReasonCompleted  = "completed"
	ReasonViolation  = "violation"
	ReasonLaunch     = "launch_error"
	ReasonProduction = "production_url"
	ReasonTool       = "tool_error"
	ReasonTimeout    = "timeout"
	ReasonCanceled   = "canceled"
)

// Errors of a failed run, matched with errors.Is.
var (
	// ErrLaunch is a launch that did not print exactly one base URL or did not exit 0 in time.
	ErrLaunch = errors.New("explore: launch failed")
	// ErrProductionURL is a launch URL that matches a deny pattern or cannot be judged.
	ErrProductionURL = errors.New("explore: launch URL refused")
	// ErrTool is a tool that failed in a way that is no violation.
	ErrTool = errors.New("explore: tool failed")
)

// Target is one project's run: where it runs and its explore block.
type Target struct {
	Project string
	Host    string
	// Dir is the checkout the commands run in.
	Dir     string
	Explore config.Explore
}

// Outcome is what a run ended as; Err is the cause of an errored run.
type Outcome struct {
	RunID  int64
	Status string
	Reason string
	// New counts the findings this run saw for the first time.
	New int
	Err error
}

// Runner runs explore runs through runtime.Runner.
type Runner struct {
	Runner runtime.Runner
	Store  *store.Store
	Clock  clock.Clock
	Locks  *HostLocks
	// ArtifactRoot holds the run directories, one folder per project.
	ArtifactRoot string
	// Log is nil for no logging.
	Log *slog.Logger
}

type violation struct{ property, message, url string }

type fuzzed struct {
	url        string
	reason     string
	err        error
	violation  bool
	tracePath  string
	violations []violation
}

// Run takes the host lock, launches, fuzzes, always cleans up and records the run (SCENARIOS EX-3 to EX-5).
func (r *Runner) Run(ctx context.Context, t Target) (Outcome, error) {
	release, err := r.Locks.Acquire(ctx, t.Host)
	if err != nil {
		return Outcome{}, err
	}
	defer release()
	rec := context.WithoutCancel(ctx)
	var id int64
	if err := r.Store.Transition(rec, func(c context.Context, tx *store.Tx) (err error) {
		id, err = tx.StartExploreRun(c, store.ExploreRun{Project: t.Project, ToolVersion: ToolVersion})
		return err
	}); err != nil {
		return Outcome{}, fmt.Errorf("explore: start the run of %s: %w", t.Project, err)
	}
	tmp := filepath.Join(r.ArtifactRoot, t.Project, fmt.Sprintf(".run-%d.tmp", id))
	final := filepath.Join(r.ArtifactRoot, t.Project, fmt.Sprintf("run-%d", id))
	f := r.fuzz(ctx, t, id, tmp)
	cleanupErr := r.cleanup(rec, t, f.url)
	out := Outcome{RunID: id, Status: store.ExploreRunErrored, Reason: f.reason, Err: f.err}
	var found []store.ExploreFinding
	if f.err == nil {
		out.Status = store.ExploreRunFinished
		if f.violation {
			f.violations, f.err = r.readViolations(rec, t, f.tracePath, filepath.Join(tmp, shotsDir))
			if f.err != nil {
				out.Status, out.Reason, out.Err = store.ExploreRunErrored, ReasonTool, f.err
			}
		}
	}
	keep := out.Err == nil && len(f.violations) > 0
	if keep {
		if err := os.Rename(tmp, final); err != nil {
			return Outcome{}, fmt.Errorf("explore: move run directory %s to %s: %w", tmp, final, err)
		}
	} else if err := os.RemoveAll(tmp); err != nil {
		r.log().ErrorContext(ctx, "explore: remove the run directory", "project", t.Project, "run_id", id, "err", err)
	}
	reason := out.Reason
	if cleanupErr != nil {
		reason += "; cleanup failed: " + cleanupErr.Error()
		r.log().ErrorContext(ctx, "explore: cleanup failed", "project", t.Project, "run_id", id, "err", cleanupErr)
	}
	if err := r.Store.Transition(rec, func(c context.Context, tx *store.Tx) error {
		if keep {
			for _, v := range f.violations {
				fd, created, err := tx.UpsertExploreFinding(c, r.finding(t, id, final, f.url, v))
				if err != nil {
					return err
				}
				if created {
					out.New++
					found = append(found, fd)
				}
			}
		}
		return tx.FinishExploreRun(c, id, out.Status, reason)
	}); err != nil {
		return Outcome{}, fmt.Errorf("explore: record run %d of %s: %w", id, t.Project, err)
	}
	if keep && out.New == 0 {
		if err := os.RemoveAll(final); err != nil {
			r.log().ErrorContext(ctx, "explore: remove a run directory with no new finding", "project", t.Project, "run_id", id, "err", err)
		}
	}
	r.prune(rec, t)
	out.Reason = reason
	r.log().InfoContext(ctx, "explore: run ended", "project", t.Project, "run_id", id, "status", out.Status,
		"reason", reason, "new_findings", out.New)
	return out, nil
}

func (r *Runner) finding(t Target, id int64, dir, baseURL string, v violation) store.ExploreFinding {
	trace := filepath.Join(dir, traceFile)
	return store.ExploreFinding{Project: t.Project, RunID: id, Property: v.property,
		Fingerprint: Fingerprint(t.Explore.Tool, v.property, v.message, v.url), TracePath: trace,
		Screenshots: shots(filepath.Join(dir, shotsDir)),
		ReproCmd:    strings.Join(reproArgv(t.Explore, baseURL, trace), " ")}
}

func shots(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// fuzz launches and runs the tool; it returns the URL launched (empty when none) whatever the end.
func (r *Runner) fuzz(ctx context.Context, t Target, id int64, tmp string) fuzzed {
	ex := t.Explore
	launch, err := r.Runner.Run(ctx, runtime.Cmd{Argv: ex.Launch, Dir: t.Dir, Timeout: ex.LaunchTimeout.Std()})
	if err != nil {
		return fuzzed{reason: classify(ctx, err, ReasonLaunch), err: fmt.Errorf("%w: %s: %w", ErrLaunch, ex.Launch, err)}
	}
	base, err := singleURL(launch.Stdout)
	if err != nil {
		return fuzzed{reason: ReasonLaunch, err: fmt.Errorf("%w: %s: %w", ErrLaunch, ex.Launch, err)}
	}
	if err := checkURL(base, ex.DenyURLs); err != nil {
		return fuzzed{url: base, reason: ReasonProduction, err: err}
	}
	if err := os.MkdirAll(tmp, 0o750); err != nil {
		return fuzzed{url: base, reason: ReasonTool, err: fmt.Errorf("%w: run directory %s: %w", ErrTool, tmp, err)}
	}
	_, err = r.Runner.Run(ctx, runtime.Cmd{Argv: ToolArgv(ex, base, filepath.Join(tmp, traceFile)), Dir: t.Dir,
		Timeout: ex.TimeLimit.Std() + ToolGrace})
	var ee *runtime.ExitError
	switch {
	case err == nil:
		return fuzzed{url: base, reason: ReasonCompleted}
	case errors.As(err, &ee) && ee.Code == ExitViolation:
		return fuzzed{url: base, reason: ReasonViolation, violation: true, tracePath: filepath.Join(tmp, traceFile)}
	default:
		return fuzzed{url: base, reason: classify(ctx, err, ReasonTool), err: fmt.Errorf("%w: %w", ErrTool, err)}
	}
}

// classify names why a call failed: a canceled run, a timeout or the given reason.
func classify(ctx context.Context, err error, other string) string {
	switch {
	case ctx.Err() != nil:
		return ReasonCanceled
	case errors.Is(err, runtime.ErrTimeout):
		return ReasonTimeout
	}
	return other
}

// cleanup always runs explore.cleanup, on a context that survives a cancel.
func (r *Runner) cleanup(ctx context.Context, t Target, baseURL string) error {
	_, err := r.Runner.Run(ctx, runtime.Cmd{Argv: t.Explore.Cleanup, Dir: t.Dir, Timeout: CleanupTimeout,
		Env: []string{URLEnv + "=" + baseURL}})
	if err != nil {
		return fmt.Errorf("%s: %w", t.Explore.Cleanup, err)
	}
	return nil
}

// readViolations reads the violations of a trace and extracts its screenshots; none found is an error.
func (r *Runner) readViolations(ctx context.Context, t Target, trace, shots string) ([]violation, error) {
	res, err := r.Runner.Run(ctx, runtime.Cmd{Argv: []string{toolBin, "trace", trace, "--json"}, Dir: t.Dir,
		Timeout: runtime.ToolTimeout})
	if err != nil {
		return nil, fmt.Errorf("%w: read trace %s: %w", ErrTool, trace, err)
	}
	vs, err := ParseViolations(res.Stdout)
	if err != nil {
		return nil, fmt.Errorf("%w: trace %s: %w", ErrTool, trace, err)
	}
	if len(vs) == 0 {
		return nil, fmt.Errorf("%w: the tool exited %d but trace %s holds no violation; a violation is never read as a pass",
			ErrTool, ExitViolation, trace)
	}
	if _, err := r.Runner.Run(ctx, runtime.Cmd{Argv: []string{toolBin, "trace", trace, "--screenshots", shots}, Dir: t.Dir,
		Timeout: runtime.ToolTimeout}); err != nil {
		r.log().WarnContext(ctx, "explore: screenshots not extracted", "project", t.Project, "err", err)
	}
	return vs, nil
}

type traceLine struct {
	Type     string `json:"type"`
	Property string `json:"property"`
	Message  string `json:"message"`
	URL      string `json:"url"`
}

// ParseViolations reads the JSONL of `bombadil trace --json` and returns its violation lines.
func ParseViolations(jsonl []byte) ([]violation, error) {
	var out []violation
	sc := bufio.NewScanner(bytes.NewReader(jsonl))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var l traceLine
		if err := json.Unmarshal(line, &l); err != nil {
			return nil, fmt.Errorf("unreadable trace line %q: %w", line, err)
		}
		if l.Type == violationType {
			out = append(out, violation{property: l.Property, message: l.Message, url: l.URL})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("unreadable trace: %w", err)
	}
	return out, nil
}

// singleURL is the one non-empty stdout line of launch.
func singleURL(stdout []byte) (string, error) {
	var lines []string
	for l := range strings.SplitSeq(string(stdout), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 {
		return "", fmt.Errorf("printed %d lines; print exactly one line, the base URL", len(lines))
	}
	return lines[0], nil
}

// checkURL refuses a URL that is no http(s) URL with a host, or that matches a deny pattern; an empty deny list
// leaves the first check on.
func checkURL(raw string, deny []string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%w: %q is no http(s) URL with a host; make launch print the base URL", ErrProductionURL, raw)
	}
	for _, p := range deny {
		re, err := regexp.Compile(p)
		if err != nil {
			return fmt.Errorf("%w: deny pattern %q does not compile: %w; fix explore.deny_urls", ErrProductionURL, p, err)
		}
		if re.MatchString(raw) {
			return fmt.Errorf("%w: %q matches the deny pattern %q; point launch at a seeded test instance", ErrProductionURL, raw, p)
		}
	}
	return nil
}

// ToolArgv is the tool command of a run: pinned tool, specs, time limit and output file.
func ToolArgv(ex config.Explore, baseURL, trace string) []string {
	argv := []string{toolBin, "browser", "test", "--headless", "--time-limit", fmt.Sprintf("%ds", int(ex.TimeLimit.Std().Seconds())),
		"--output-path", trace, baseURL}
	return append(argv, ex.Specs...)
}

func reproArgv(ex config.Explore, baseURL, trace string) []string {
	argv := []string{toolBin, "browser", "test", "--headless", "--reproduce=" + trace, baseURL}
	return append(argv, ex.Specs...)
}

func (r *Runner) log() *slog.Logger {
	if r.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Log
}
