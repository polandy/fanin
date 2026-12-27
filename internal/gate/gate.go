// Package gate reads a PR from its forge and answers GREEN, PENDING or RED with reasons, or an error. It decides
// nudges, readies and waits, never the merge: the forge's branch protection merges (concept D4). An unreadable
// answer is an error, never a verdict (see SCENARIOS FP-6).
package gate

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
)

// The gate sentinels; match them with errors.Is.
var (
	// ErrUnreadable is a PR, file list or review the gate cannot read; it is never a verdict.
	ErrUnreadable = errors.New("gate: unreadable")
	// ErrUnreachable ends a gate whose reads kept failing; nobody is nudged (see SCENARIOS GH-6).
	ErrUnreachable = errors.New("gate unreachable")
)

// Verdict is the gate's answer for one PR head.
type Verdict string

// The verdicts; GREEN docs, GREEN code and NOCI are Gitea's (see SCENARIOS GT-3, GT-4).
const (
	Green     Verdict = "GREEN"
	GreenDocs Verdict = "GREEN docs"
	GreenCode Verdict = "GREEN code"
	NoCI      Verdict = "NOCI"
	Pending   Verdict = "PENDING"
	Red       Verdict = "RED"
)

// AllVerdicts lists every Verdict.
var AllVerdicts = []Verdict{Green, GreenDocs, GreenCode, NoCI, Pending, Red}

// IsGreen reports whether v lets the PR merge.
func (v Verdict) IsGreen() bool { return v == Green || v == GreenDocs || v == GreenCode }

// Wait says why a gate is PENDING; the wait policy treats Gitea's WaitNoChecks apart (see SCENARIOS GT-4).
type Wait string

// The pending reasons.
const (
	WaitChecks           Wait = "checks running"
	WaitQueued           Wait = "checks queued"
	WaitRequired         Wait = "required checks not started"
	WaitAdvisory         Wait = "advisory checks pending"
	WaitNoChecks         Wait = "no checks"
	WaitMergeable        Wait = "mergeable UNKNOWN"
	WaitChecksUnreadable Wait = "statuses unreadable"
	WaitFilesUnreadable  Wait = "files unreadable"
	WaitRerun            Wait = "re-run of the red check pending"
	WaitStopped          Wait = "rerun of the CI fanind stopped pending"
	WaitFull             Wait = "full checks not green"
)

// Cause says what a RED verdict needs: the scheduler nudges a CI, review or conflict red and blocks the rest.
type Cause string

// The causes of a RED verdict.
const (
	// CauseClosed is a PR that is not open or aims at the wrong base.
	CauseClosed Cause = "closed"
	// CauseConflict is a PR that does not merge cleanly.
	CauseConflict Cause = "conflict"
	// CauseCI is a failed check, with or without a review red.
	CauseCI Cause = "ci"
	// CauseReview is a review red with every other check green.
	CauseReview Cause = "review"
	// CauseNoReview is a head without any review, with every other check green; fanin's own review run answers it.
	CauseNoReview Cause = "no_review"
	// CauseNoVerify is a head without a fanin/verify verdict, with every CI check green and a verify run required for
	// its diff; fanin's own verify run answers it.
	CauseNoVerify Cause = "no_verify"
	// CauseVerify is a head whose fanin/verify status is not a pass, with every CI check green.
	CauseVerify Cause = "verify"
	// CauseTimeout is a PR whose checks stayed pending past the wait limits.
	CauseTimeout Cause = "timeout"
	// CauseOwner is a green PR whose diff loosens a guarded file; only the owner's go releases it (SCENARIOS QL-6).
	CauseOwner Cause = "owner"
	// CauseUnposted is a PR whose required checks nobody posted within the wait limits (SCENARIOS GH-20).
	CauseUnposted Cause = "unposted"
	// CauseOutage is a head whose checks never started because its workflow runs ended in startup_failure: a forge
	// CI outage, not a broken gate (SCENARIOS GH-56).
	CauseOutage Cause = "forge_outage"
	// CauseSeries is a PR that adds a series number the base took since the branch point (SCENARIOS MG-30).
	CauseSeries Cause = "series"
)

// ReviewContext is the commit status the review run posts on the PR head (concept D5).
const ReviewContext = "fanin/review"

// VerifyContext is the commit status the verify run posts on the PR head (docs/dev/spec/verify.md).
const VerifyContext = "fanin/verify"

// Result is one gate answer.
type Result struct {
	Verdict Verdict
	// Title is the PR title, set for a green verdict.
	Title string
	// Draft marks a green verdict of a draft PR: the forge refuses its merge until it is marked ready.
	Draft bool
	// Wait is set for PENDING only.
	Wait Wait
	// Cause is set for RED only.
	Cause Cause
	// Also lists the further causes of a RED whose reasons name more than one (SCENARIOS GH-17).
	Also    []Cause
	Reasons []string
	// Head is the PR head a green verdict or a CauseReview or CauseNoReview RED is for.
	Head string
	// Failed names the failed checks of a CauseCI RED; the scheduler sets it, with Head, from the PR it read.
	Failed []string
	// RedKey is the red-cause key of a CauseCI RED: Failed with the failing step and first error of each; the
	// scheduler sets it, and it is empty when the CI log gave none.
	RedKey string
	// Reviewer is the review context a green GitHub verdict passed; empty when the gate names none.
	Reviewer string
	// Unposted names the required checks nobody posted yet, set for a PENDING verdict (SCENARIOS GH-20, GH-22).
	Unposted []string
	// Runs is the workflow run state of the head, read only while a required check has not started (GH-29).
	Runs forge.RunState
	// Queued and Running count the pending checks by phase, with the age of the oldest (SCENARIOS GH-22).
	Queued, Running Jobs
	// Pending names the pending checks of a PENDING verdict, in forge order.
	Pending []string
	// Behind counts the base commits the head lacks, set for a CauseBehind RED.
	Behind int
	// Advisory names the pending checks outside Target.Required: they hold the gate for the advisory wait only; a
	// verdict reached after it lists them as a note.
	Advisory []string
	// Rerun is the CI RED a WaitRerun PENDING holds back: the failed checks all ran before the fix round.
	Rerun *Result
	// RerunGreen marks a green verdict reached after the gate awaited a re-run of a red check (SCENARIOS GH-91).
	RerunGreen bool
	// Checkable marks a CauseOwner RED the second guard check may clear (SCENARIOS QL-55).
	Checkable bool
	// GuardFiles are the guarded files that check judges, set with Checkable only.
	GuardFiles []string
	// QuickGreen says every check but the full checks is green and the review is ready: enough for the merge line, never
	// for a merge. It is set, like AllGreen and FullMissing, only with Target.FullChecks (SCENARIOS GH-118).
	QuickGreen bool
	// AllGreen says each full check has the state success on Head too; only then the verdict is green.
	AllGreen bool
	// FullMissing names the full checks without a success on the head, set for every verdict.
	FullMissing []string
	// FullChecks are the Target.FullChecks the answer was read with.
	FullChecks []string
}

// String renders r as the loop shows it: "GREEN <title>", "PENDING: checks running", "RED: a; b".
func (r Result) String() string {
	if r.Verdict.IsGreen() {
		out := strings.TrimSpace(string(r.Verdict) + " " + r.Title)
		if len(r.Advisory) > 0 {
			out += " (advisory, not waited for: " + strings.Join(r.Advisory, ", ") + ")"
		}
		return out
	}
	reasons := r.Reasons
	if r.Verdict == Pending {
		if r.Queued.Count > 0 {
			reasons = append(slices.Clone(reasons), "queued "+r.Queued.String())
		}
		if r.Running.Count > 0 {
			reasons = append(slices.Clone(reasons), "running "+r.Running.String())
		}
	}
	if r.Verdict == Pending && len(r.Pending) > 0 {
		reasons = append(slices.Clone(reasons), "pending: "+strings.Join(r.Pending, ", "))
	}
	if len(r.Advisory) > 0 && r.Verdict != Pending {
		reasons = append(slices.Clone(reasons), "advisory, not waited for: "+strings.Join(r.Advisory, ", "))
	}
	if len(reasons) == 0 {
		return string(r.Verdict)
	}
	return string(r.Verdict) + ": " + strings.Join(reasons, "; ")
}

// Reader is what the gate reads from a forge.
type Reader interface {
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
	Files(ctx context.Context, repo string, number int) ([]string, error)
}

// Target is the PR one gate reads.
type Target struct {
	Kind   forge.Kind
	Repo   string
	Number int
	// Base is the branch the PR must aim at; Gitea refuses any other (see SCENARIOS GT-5).
	Base string
	// Required are the check names the head must post (SCENARIOS GH-22).
	Required []string
	// FullChecks are the costly checks a merge needs as success and quick green leaves out; GitHub only (GH-118).
	FullChecks []string
	// Now is the time the ages of pending checks are measured against; zero reports no age.
	Now time.Time
	// AdvisoryDone says the advisory wait is used up, so pending checks outside Required hold nothing.
	AdvisoryDone bool
	// GuardPaths are the quality.guard_paths globs; a green PR whose diff loosens one of them, or one of the fixed
	// pathglob.LoosenCheckPaths, is RED (QL-6, QL-61).
	GuardPaths []string
	// Mirror, when set, judges a Gitea PR by the project's CI mirror run on its head instead of the forge's
	// checks (SCENARIOS GT-11).
	Mirror Mirror
	// OwnerPathsFile is the repo file on Base listing the paths whose change needs the owner's go (QL-16).
	OwnerPathsFile string
	// SharedPaths are the project's scope_shared_paths; one the PR only tightens is no changed owner path (QL-59).
	SharedPaths []string
	// GuardGo says the owner gave the go for this PR, so neither a loosening guarded diff nor an owner path holds it.
	GuardGo bool
	// GuardCleared is the head the second guard check cleared, "" for none; it releases a checkable PR on exactly
	// that head (SCENARIOS QL-55).
	GuardCleared string
	// VerifyRequired says a fanin/verify verdict is needed for this PR's diff (verify_run.required_for); without it
	// the gate ignores that status.
	VerifyRequired bool
	// ReviewParallel makes a not-ready review on the head RED while CI still runs (SCENARIOS GH-46).
	ReviewParallel bool
	// Series are the numbered series a PR must not share with what Base added since the branch point (MG-30).
	Series []clash.Series
	// Reserved, when set, holds the numbers the PR's task reserved; every new file of Series must use one (CH-53).
	Reserved *Reserved
	// EarlierReds are the red CI verdicts already recorded for the PR's task; a red check whose newest run ended
	// before the one on its head is a result the fix round has not replaced yet (SCENARIOS GH-91).
	EarlierReds []EarlierRed
	// Stopped are the workflow runs fanind cancelled itself; what they left on their head is never red (GH-123).
	Stopped StoppedCI
	// Learned is the red cause of the PR's learn task; its body must carry the Learned section and trailer (LR-8).
	Learned string
	// LearnPR is set when the open task of the PR is labelled learn: its PR adds files and edits only Markdown.
	LearnPR bool
	// TimingCheck turns on the check that turns a diff which only loosens test timing RED (QL-39).
	TimingCheck bool
}

// Read reads t once and returns its verdict; a read that fails is an error wrapping ErrUnreadable.
func Read(ctx context.Context, r Reader, t Target) (Result, error) {
	res, head, err := read(ctx, r, t)
	if err != nil {
		return res, err
	}
	out, err := guards(ctx, r, t, res, head)
	if err != nil {
		return out, err
	}
	return out.keepFull(res), nil
}

// guards runs the checks of the PR's content on the answer res for head; each can only turn it RED.
func guards(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	var err error
	if res.Verdict != Red && head != "" && len(t.Series) > 0 {
		res, err = numberGuards(ctx, r, t, res, head)
	}
	if err == nil && res.Verdict != Red && head != "" && (t.Learned != "" || t.LearnPR) {
		res, err = learnedGuard(ctx, r, t, res, head)
	}
	if err == nil && timingCheck(t, res) {
		res, err = timingGuard(ctx, r, t, res)
	}
	if err != nil || !res.Verdict.IsGreen() || t.GuardGo {
		return res, err
	}
	return ownerFindings(ctx, r, t, res)
}

func read(ctx context.Context, r Reader, t Target) (Result, string, error) {
	if t.Repo == "" || t.Number <= 0 {
		return Result{}, "", fmt.Errorf("%w: gate of repo %q PR %d; pass the repo and a PR number above 0",
			forge.ErrInvalidRequest, t.Repo, t.Number)
	}
	if len(t.FullChecks) > 0 && t.Kind != forge.KindGitHub {
		return Result{}, "", fmt.Errorf("%w: gate.full_checks %v of %s on forge kind %q; only the GitHub gate reads "+
			"them, so drop the key", forge.ErrInvalidRequest, t.FullChecks, t.Repo, t.Kind)
	}
	switch t.Kind {
	case forge.KindGitHub:
		pr, err := r.PR(ctx, t.Repo, t.Number)
		if err != nil {
			return Result{}, "", fmt.Errorf("%w: PR %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
		}
		res := GitHub(pr, t)
		if (res.Wait == WaitRequired && len(res.Unposted) > 0) || res.Wait == WaitNoChecks {
			if rr, ok := r.(forge.RunReader); ok {
				runs, err := rr.Runs(ctx, t.Repo, pr.HeadSHA)
				if err != nil {
					return Result{}, "", fmt.Errorf("%w: runs of %s on %s: %w", ErrUnreadable, t.Repo, pr.HeadSHA, err)
				}
				res.Runs = runs
			}
			if !res.Runs.Active && len(res.Runs.StartupFailed) > 0 {
				res = outage(pr.HeadSHA, res.Runs.StartupFailed).keepFull(res)
			}
		}
		return t.awaitStopped(res, pr.HeadSHA), pr.HeadSHA, nil
	case forge.KindGitea:
		if t.Mirror != nil {
			return readGiteaMirror(ctx, r, t)
		}
		return readGitea(ctx, r, t)
	default:
		return Result{}, "", fmt.Errorf("%w: forge kind %q of %s; use one of %v", forge.ErrInvalidRequest, t.Kind,
			t.Repo, forge.AllKinds)
	}
}

// The docs-only rule's paths (see SCENARIOS GH-12).
const (
	docsDir   = "docs"
	docExt    = ".md"
	agentFile = "CLAUDE.md"
	agentDir  = ".claude"
)

// DocsOnly reports whether files is non-empty and every path is under docs/ or ends in .md, where any CLAUDE.md
// and anything under .claude/ count as code (see SCENARIOS GH-12).
func DocsOnly(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if path.Base(f) == agentFile || f == agentDir || strings.HasPrefix(f, agentDir+"/") ||
			strings.Contains(f, "/"+agentDir+"/") {
			return false
		}
		if !strings.HasPrefix(f, docsDir+"/") && !strings.HasSuffix(f, docExt) {
			return false
		}
	}
	return true
}

// failed reports whether a CI check counts against the PR; an unknown state counts as failed (fail closed).
func failed(s forge.CheckState) bool {
	return s != forge.CheckSuccess && s != forge.CheckSkipped && s != forge.CheckPending
}

// sortChecks splits checks into failed names and the queued and running phases, in forge order. A required
// check that is Expected is not a job at all.
func sortChecks(checks []forge.Check, now time.Time) (bad []string, queued, running Jobs) {
	for _, c := range checks {
		switch {
		case c.State == forge.CheckPending && c.Expected:
		case c.State == forge.CheckPending && c.Queued:
			queued.add(c, now)
		case c.State == forge.CheckPending:
			running.add(c, now)
		case failed(c.State):
			bad = append(bad, c.Name+" "+string(c.State))
		}
	}
	return bad, queued, running
}

// notStarted names the required checks that are Expected or missing from checks, in config order and then the
// Expected ones in forge order, each once.
func notStarted(checks []forge.Check, required []string) []string {
	var names []string
	add := func(n string) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for _, c := range checks {
		if c.Expected {
			add(c.Name)
		}
	}
	for _, n := range required {
		if !slices.ContainsFunc(checks, func(c forge.Check) bool { return c.Name == n && !c.Expected }) {
			add(n)
		}
	}
	return names
}

// waitFor is the pending result of checks that are not all done: queued only when no job runs, else running.
func waitFor(queued, running Jobs, unposted, names []string) Result {
	w := WaitChecks
	if running.Count == 0 && queued.Count > 0 {
		w = WaitQueued
	}
	res := pending(w)
	res.Queued, res.Running, res.Unposted, res.Pending = queued, running, unposted, names
	return res
}

func red(c Cause, reasons ...string) Result { return Result{Verdict: Red, Cause: c, Reasons: reasons} }
func pending(w Wait) Result                 { return Result{Verdict: Pending, Wait: w, Reasons: []string{string(w)}} }
func green(v Verdict, title, head string) Result {
	return Result{Verdict: v, Title: title, Head: head}
}
