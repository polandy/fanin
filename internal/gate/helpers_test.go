package gate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/store"
)

const (
	repo    = "acme/widget"
	number  = 42
	title   = "feat: add the widget"
	headSHA = "abc123def456"
	base    = "main"
	project = "alpha"
	taskID  = "t-1"
	docFile = "docs/a.md"

	waitTimer = "gate_wait+30s"
	pollTimer = "gate_poll+1m0s"

	retry1m     = "gate_retry+1m0s"
	retry2m     = "gate_retry+2m0s"
	retryCapped = "gate_retry+10m0s"
	settleTimer = "gate_settle+20s"
)

var start = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

var (
	errBroken = errors.New("broken JSON")
)

// read is one forge answer of the fake.
type read struct {
	pr  forge.PR
	err error
}

// fakeForge answers PR from a queue (the last answer repeats) and Files from fixed values.
type fakeForge struct {
	reads    []read
	files    []string
	filesErr error
	prCalls  int
	fileCall int
	// runs, when set, answers the workflow run state of the head; runsErr fails it.
	runs    *forge.RunState
	runsErr error
	// behind is how many base commits the head lacks; baseErr fails the compare.
	behind  int
	baseErr error
}

func (f *fakeForge) BaseAhead(context.Context, string, string, string) (forge.BaseDiff, error) {
	return forge.BaseDiff{Commits: f.behind}, f.baseErr
}

func (f *fakeForge) UpdateBranch(context.Context, string, int, string) (string, error) {
	return "", nil
}

func (f *fakeForge) Runs(context.Context, string, string) (forge.RunState, error) {
	if f.runs == nil {
		return forge.RunState{}, nil
	}
	return *f.runs, f.runsErr
}

func (f *fakeForge) PR(_ context.Context, gotRepo string, gotNumber int) (forge.PR, error) {
	if gotRepo != repo || gotNumber != number {
		return forge.PR{}, forge.ErrNotFound
	}
	i := min(f.prCalls, len(f.reads)-1)
	f.prCalls++
	return f.reads[i].pr, f.reads[i].err
}

func (f *fakeForge) Files(context.Context, string, int) ([]string, error) {
	f.fileCall++
	return f.files, f.filesErr
}

// Patches answers a diff that names no file.
func (f *fakeForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) { return nil, nil }

// noDiffs hides the diff read of a forge.
type noDiffs struct{ gate.Reader }

func answer(pr forge.PR) *fakeForge { return &fakeForge{reads: []read{{pr: pr}}} }

func failing(err error) *fakeForge { return &fakeForge{reads: []read{{err: err}}} }

// fakeTimers records the armed timers, or fails every arm with err.
type fakeTimers struct {
	armed []store.Timer
	err   error
}

func (f *fakeTimers) ArmTimer(_ context.Context, tm store.Timer) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.armed = append(f.armed, tm)
	return tm.Kind + "-id", nil
}

// openPR is an open, mergeable PR whose CI and review passed on its head.
func openPR(checks ...forge.Check) forge.PR {
	if checks == nil {
		checks = []forge.Check{check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")}
	}
	return forge.PR{Repo: repo, Number: number, Title: title, State: forge.StateOpen, Mergeable: forge.MergeableYes,
		HeadBranch: "feat/widget", HeadSHA: headSHA, BaseBranch: base, Checks: checks}
}

func check(name string, state forge.CheckState, minute int) forge.Check {
	return forge.Check{Name: name, State: state, UpdatedAt: start.Add(time.Duration(minute) * time.Minute)}
}

// expected is a required check nobody has posted yet (GitHub's EXPECTED).
func expected(name string) forge.Check {
	return forge.Check{Name: name, State: forge.CheckPending, Expected: true}
}

// requiredFor is the PENDING result of no running job and the required checks names not started.
func requiredFor(names ...string) gate.Result {
	res := pendingFor(gate.WaitRequired)
	res.Unposted = names
	return res
}

func review(state forge.CheckState, minute int, text string) forge.Check {
	c := check(gate.ReviewContext, state, minute)
	c.Description = text
	return c
}

func githubTarget() gate.Target {
	return gate.Target{Kind: forge.KindGitHub, Repo: repo, Number: number, Base: base}
}

func giteaTarget() gate.Target {
	return gate.Target{Kind: forge.KindGitea, Repo: repo, Number: number, Base: base}
}

// at is t with the clock at the given minute after start and the required checks.
func at(t gate.Target, minute int, required ...string) gate.Target {
	t.Now, t.Required = start.Add(time.Duration(minute)*time.Minute), required
	return t
}

// limits are the schema defaults of the gate section (see SCENARIOS GH-7, GT-4).
func limits() config.Gate {
	return config.Gate{
		GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
			Settle: config.Duration(20 * time.Second), AdvisoryWait: config.Duration(20 * time.Minute), RequiredWait: config.Duration(15 * time.Minute), MaxWaits: 12,
			StatusURL: "https://www.githubstatus.com/api/v2/components.json", StatusComponent: "Actions",
			StatusInterval: config.Duration(5 * time.Minute), CancelRejectedCI: true},
		Gitea:           config.GiteaGate{PollInterval: config.Duration(60 * time.Second), NociAfterPolls: 5, MaxPolls: 40},
		ReviewParallel:  true,
		NetworkOutage:   config.Duration(2 * time.Hour),
		RateLimitResets: 3,
	}
}

func mustRead(t *testing.T, f *fakeForge, tg gate.Target) gate.Result {
	t.Helper()
	got, err := gate.Read(context.Background(), f, tg)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return got
}

// runningFor is the PENDING result of count running checks, the oldest running for age.
func runningFor(count int, age time.Duration) gate.Result {
	res := pendingFor(gate.WaitChecks)
	res.Running = gate.Jobs{Count: count, Oldest: age}
	return res
}

// queuedCheck is a check run that waits for a runner since minute.
func queuedCheck(name string, minute int) forge.Check {
	c := check(name, forge.CheckPending, minute)
	c.Queued = true
	return c
}

// queuedZeroTime is a queued check run the forge gave no time.
func queuedZeroTime(name string) forge.Check {
	return forge.Check{Name: name, State: forge.CheckPending, Queued: true}
}

// pendingFor is the PENDING result of wait w.
func pendingFor(w gate.Wait) gate.Result {
	return gate.Result{Verdict: gate.Pending, Wait: w, Reasons: []string{string(w)}}
}

// alsoFor is res with the further causes also.
func alsoFor(res gate.Result, also ...gate.Cause) gate.Result {
	res.Also = also
	return res
}

// redFor is the RED result with reasons.
func redFor(cause gate.Cause, reasons ...string) gate.Result {
	return gate.Result{Verdict: gate.Red, Cause: cause, Reasons: reasons}
}

// redAt is redFor with the PR head the verdict is for.
func redAt(cause gate.Cause, reasons ...string) gate.Result {
	res := redFor(cause, reasons...)
	res.Head = headSHA
	return res
}

// run is a check run that started at minute from and ended at minute to (a pending run has no end).
func run(name string, state forge.CheckState, from, to int) forge.Check {
	c := forge.Check{Name: name, State: state, StartedAt: start.Add(time.Duration(from) * time.Minute)}
	c.UpdatedAt = start.Add(time.Duration(to) * time.Minute)
	if state == forge.CheckPending {
		c.UpdatedAt = c.StartedAt
	}
	return c
}
