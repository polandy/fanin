package review

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// The limits of the evidence a review prompt carries (SCENARIOS OC-9).
const (
	// LogMax is the most bytes of one run's failed-step log, its tail.
	LogMax = 8000
	// MaxLogs is the most failed runs whose logs the prompt carries.
	MaxLogs = 3
)

// The headers that keep fanind's evidence apart from the worker's claims in the prompt.
const (
	EvidenceHeader = "Evidence collected by fanind (verified)"
	ClaimsHeader   = "Worker's report (unverified claims)"
	// WaiversHeader heads the owner's answered questions of the task.
	WaiversHeader = "Owner decisions (waivers)"
	// KnownKeysHeader heads the rule keys of the project's earlier findings.
	KnownKeysHeader = "Known rule keys of this project; reuse one when it fits, write a new key only for a new rule"
)

// ErrEvidence is evidence fanind cannot attach as configured; match it with errors.Is.
var ErrEvidence = errors.New("review: unusable evidence")

// evidence is the prompt part fanind adds to a run and the files the review must name as inspected.
type evidence struct {
	text  string
	files []File
	// shots are the PR body's screenshots; one with a Problem is a finding the review must report.
	shots []Screenshot
	// undocumented are the PR body's decisions without a spec change; the review must not be ready (OC-52).
	undocumented []string
	// invalidMap is the feature map the PR changes that does not load; the review must not be ready (VF-67).
	invalidMap *invalidMap
	// facts are the verdicts fanind computed and stated as facts (OC-63).
	facts []model.Fact
	// mergeBase is the merge base of the head with the base the review reads the PR from (OC-87).
	mergeBase string
}

// collect reads the head's checks, the failed-step logs, the render files, the PR body's screenshots and its decisions
// without a spec change into the prompt part of the run.
func (r *Reviewer) collect(ctx context.Context, req Request, pr forge.PR, wt string) (evidence, error) {
	var b strings.Builder
	order, err := r.writeCommitOrder(ctx, &b, req, pr)
	if err != nil {
		return evidence{}, err
	}
	fmt.Fprintf(&b, "\n## %s\n\nfanind read this from the forge itself, for head %s.\n\nChecks:\n", EvidenceHeader,
		pr.HeadSHA)
	failed := false
	n := 0
	for _, c := range req.Stopped.Hold(pr.HeadSHA, forge.LatestPerCheck(pr.Checks)) {
		if c.Name == gate.ReviewContext && !c.CheckRun {
			continue
		}
		n++
		fmt.Fprintf(&b, "- %s: %s\n", oneLine(c.Name, TextLimit), c.State)
		failed = failed || c.State == forge.CheckFailure || c.State == forge.CheckCancelled
	}
	if n == 0 {
		b.WriteString("- none\n")
	}
	if failed {
		if err := r.writeLogs(ctx, &b, req, pr); err != nil {
			return evidence{}, err
		}
	}
	files, err := r.collectRender(ctx, req, pr, wt)
	if err != nil {
		return evidence{}, err
	}
	writeFiles(&b, files)
	shots, err := r.collectScreenshots(ctx, pr, wt)
	if err != nil {
		return evidence{}, err
	}
	writeScreenshots(&b, shots)
	writeScreenshotCheck(&b, shots, r.cfg.ScreenshotCheck, pr.HeadSHA)
	files = append(files, screenshotFiles(shots)...)
	invalid, err := r.writeFeatureMap(ctx, &b, req, wt)
	if err != nil {
		return evidence{}, err
	}
	missing, err := r.writeDecisionSpecs(ctx, &b, req, pr.Body)
	if err != nil {
		return evidence{}, err
	}
	writeOutside(&b, req.Scope)
	writeWaivers(&b, req.Waivers)
	writeKnownKeys(&b, req.KnownKeys)
	writeClaim(&b, req.Claim)
	return evidence{text: b.String(), files: files, shots: shots, undocumented: missing,
		invalidMap: invalid, facts: []model.Fact{order}}, nil
}

func (r *Reviewer) writeLogs(ctx context.Context, b *strings.Builder, req Request, pr forge.PR) error {
	cl, ok := r.forge.(forge.CILogs)
	if !ok {
		return fmt.Errorf("%w: a check on %s@%s failed and the forge reads no CI logs; review this PR by hand",
			ErrEvidence, req.Repo, pr.HeadSHA)
	}
	logs, err := cl.FailedLogs(ctx, req.Repo, pr.HeadSHA)
	if err != nil {
		return fmt.Errorf("review: failed-step logs of %s@%s: %w", req.Repo, pr.HeadSHA, err)
	}
	fmt.Fprintf(b, "\nFailed-step logs, the last %d bytes of each:\n", LogMax)
	for i, l := range logs {
		if i == MaxLogs {
			fmt.Fprintf(b, "\n(%d more failed runs not shown)\n", len(logs)-MaxLogs)
			break
		}
		fmt.Fprintf(b, "\n### %s (run %d)\n\n", oneLine(l.Name, TextLimit), l.ID)
		writeFenced(b, tail(l.Text, LogMax))
	}
	if len(logs) == 0 {
		b.WriteString("- none: the forge lists no failed run on this head\n")
	}
	return nil
}

func writeWaivers(b *strings.Builder, ws []Waiver) {
	if len(ws) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## %s\n\nThe owner answered these questions on this task. A finding the owner's answer "+
		"waived is not a blocker: do not list it under Blockers and do not make it the reason for not ready; "+
		"you may name it once as an accepted deviation.\n\n", WaiversHeader)
	for _, w := range ws {
		fmt.Fprintf(b, "- question: %s\n  answer: %s\n", oneLine(w.Question, TextLimit), oneLine(w.Answer, TextLimit))
	}
}

// writeKnownKeys writes the block of known rule keys, cut to KnownKeysBytes by dropping whole lines.
func writeKnownKeys(b *strings.Builder, keys []RuleKey) {
	block := "\n## " + KnownKeysHeader + "\n\n"
	listed := false
	for _, k := range keys {
		line := fmt.Sprintf("- %s (%s)\n", oneLine(k.Key, TextLimit), k.Layer)
		if len(block)+len(line) > KnownKeysBytes {
			break
		}
		block += line
		listed = true
	}
	if listed {
		b.WriteString(block)
	}
}

func writeClaim(b *strings.Builder, c *model.Result) {
	fmt.Fprintf(b, "\n## %s\n\nWhat the worker said in its last fanin_report; nothing here is checked. Check every "+
		"claim against the diff and the evidence above, and name a claim they contradict as a finding.\n\n", ClaimsHeader)
	if c == nil {
		b.WriteString("- none: the worker sent no report\n")
		return
	}
	fmt.Fprintf(b, "- kind: %s\n", c.Kind)
	if c.PR > 0 {
		fmt.Fprintf(b, "- PR: #%d\n", c.PR)
	}
	if c.Branch != "" {
		fmt.Fprintf(b, "- branch: %s\n", oneLine(c.Branch, TextLimit))
	}
	if c.Issue > 0 {
		fmt.Fprintf(b, "- issue: #%d\n", c.Issue)
	}
	b.WriteString("- text:\n\n")
	writeFenced(b, c.Text)
}

// writeFenced fences s with more backticks than any run in it, so s cannot close the fence.
func writeFenced(b *strings.Builder, s string) {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
			continue
		}
		run = 0
	}
	fence := strings.Repeat("`", max(3, longest+1))
	fmt.Fprintf(b, "%s\n%s\n%s\n", fence, strings.TrimRight(s, "\n"), fence)
}

// head is the first n bytes of s, ending on a character boundary.
func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// tail is the last n bytes of s, starting on a character boundary.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
