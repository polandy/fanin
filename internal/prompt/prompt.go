// Package prompt renders the worker prompts and nudges: embedded templates with {{INCLUDE:part}}, {{REPO}},
// {{BASE}}, {{HINT}}, {{WORKTREE}}, {{BRANCH}}, {{MIRROR}}, {{NON_ROUTINE}}, {{TIMING_RULE}}, plus a follow-up
// run's handover.
package prompt

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
)

//go:embed templates
var templates embed.FS

// Name is a template: worker[-oc][-gitea][-analyze].
type Name string

// The shipped templates.
const (
	Worker             Name = "worker"
	WorkerOC           Name = "worker-oc"
	WorkerGitea        Name = "worker-gitea"
	WorkerAnalyze      Name = "worker-analyze"
	WorkerGiteaAnalyze Name = "worker-gitea-analyze"
)

// The nudges the scheduler sends a live worker (SCENARIOS AW-10, AW-11).
const (
	NudgeContinue Name = "nudge-continue"
	NudgeSecure   Name = "nudge-secure"
	// NudgeSecurePR is NudgeSecure for a PR task: push and carry on, no report (SCENARIOS GH-19).
	NudgeSecurePR Name = "nudge-secure-pr"
	// NudgeSecured follows a pushed report that answered the secure nudge of a PR task (SCENARIOS GH-19).
	NudgeSecured Name = "nudge-secured"
	NudgeStall   Name = "nudge-stall"
	// NudgeRegate carries the reasons of a red re-gate under the merge lock (SCENARIOS MG-2).
	NudgeRegate Name = "nudge-regate"
	// NudgeCIFixed tells a worker that the base branch is green again (SCENARIOS MG-8).
	NudgeCIFixed Name = "nudge-ci-fixed"
	// NudgeCIGreen tells a ci hold's fix task that the base turned green without its fix (SCENARIOS MG-35).
	NudgeCIGreen Name = "nudge-ci-green"
	// NudgeClash tells a worker its PR clashes with another task's: the hint names both and the next free number
	// (SCENARIOS CH-32).
	NudgeClash Name = "nudge-clash"
	// NudgeFix carries the reasons of a red CI gate on the worker's PR (SCENARIOS GH-9).
	NudgeFix Name = "nudge-fix"
	// NudgeReview carries the reviewer's text of a red review (SCENARIOS GH-10, OC-8).
	NudgeReview Name = "nudge-review"
	// NudgeVerify carries the findings and the evidence location of a failed verify run (SCENARIOS VF-11).
	NudgeVerify Name = "nudge-verify"
	// NudgeConflict asks the worker to merge the base into a conflicting PR (SCENARIOS CF-1).
	NudgeConflict Name = "nudge-conflict"
	// NudgePushed asks a worker that reported pushed to open its PR and report done_pr (SCENARIOS GH-16).
	NudgePushed Name = "nudge-pushed"
	// NudgeLate offers the current run the branch an earlier run pushed and reported late (SCENARIOS WD-10).
	NudgeLate Name = "nudge-late"
	// NudgeVerifyRed tells a worker that named a test red outside its diff to finish its task anyway (SCENARIOS BR-2).
	NudgeVerifyRed Name = "nudge-verify-red"
	// NudgeOwnRed sends a worker back to fix a red its own PR caused (SCENARIOS BR-18).
	NudgeOwnRed Name = "nudge-own-red"
	// NudgeReserveGap sends a worker to merge its base: its branch lacks the number below its own (SCENARIOS CH-117).
	NudgeReserveGap Name = "nudge-reserve-gap"
	// NudgeScopeWidened tells a blocked worker that fanind widened its scope by the files in the hint (SCENARIOS SC-8).
	NudgeScopeWidened Name = "nudge-scope-widened"
	// NudgeScopeHint tells a worker to go on with the files in the hint: allowed_paths fences nothing (SCENARIOS SC-59).
	NudgeScopeHint Name = "nudge-scope-hint"
	// NudgeHygiene names the broken pr_title_pattern or commit_trailers rule in its hint (SCENARIOS PH-10).
	NudgeHygiene Name = "nudge-hygiene"
	// NudgeQuotaResumed tells a worker the model's usage limit has lifted, so it carries on (SCENARIOS GH-67).
	NudgeQuotaResumed Name = "nudge-quota-resumed"
	// NudgeHeadMoved tells a fresh run that its PR is gated on a head an earlier run pushed (SCENARIOS GH-105).
	NudgeHeadMoved Name = "nudge-head-moved"
	// NudgeNoPush answers a done_pr on a head whose red is still open: what is open and that a push is missing (SCENARIOS GH-109).
	NudgeNoPush Name = "nudge-no-push"
	// NudgeDecisions names the recorded decisions a PR description misses before its review starts (SCENARIOS AW-74).
	NudgeDecisions Name = "nudge-decisions"
)

// Names lists every shipped worker template.
var Names = []Name{Worker, WorkerOC, WorkerGitea, WorkerAnalyze, WorkerGiteaAnalyze}

// Nudges lists every shipped nudge.
var Nudges = []Name{NudgeContinue, NudgeSecure, NudgeSecurePR, NudgeSecured, NudgeStall, NudgeRegate, NudgeCIFixed, NudgeCIGreen,
	NudgeFix, NudgeReview, NudgeVerify, NudgeConflict, NudgePushed, NudgeLate, NudgeVerifyRed, NudgeOwnRed,
	NudgeReserveGap, NudgeClash, NudgeScopeWidened, NudgeScopeHint,
	NudgeHygiene, NudgeQuotaResumed, NudgeHeadMoved, NudgeNoPush, NudgeDecisions}

// ErrTemplate is a template or include part that is missing or unreadable.
var ErrTemplate = errors.New("prompt: template unavailable")

// ErrPlaceholder is a placeholder the renderer does not know.
var ErrPlaceholder = errors.New("prompt: unknown placeholder")

// Vars are the values a template takes.
type Vars struct {
	Repo string
	Base string
	Hint string
	// Worktree and Branch are the run's prepared worktree and branch (SCENARIOS SP-12).
	Worktree string
	Branch   string
	// PR is the number of the task's open PR for {{PR}}, 0 when it has none.
	PR int
	// PRRules, when set, is the project's PR title and trailer rules, appended after the template (PH-13).
	PRRules string
	// Review, when set, is appended before Log: the review comment of a RED with more causes (SCENARIOS GH-17).
	Review string
	// Log, when set, is appended in a code fence: the digest of the failed CI log.
	Log string
	// Lint, when set, is appended after Log with LintInstruction: the findings of a red lint check.
	Lint string
	// Instructions, when set, are the project's standing rules, appended after the template (WI-5).
	Instructions string
	// Lessons, when set, is appended as it is: the project's hot lessons (SCENARIOS QL-28).
	Lessons string
	// Handover, when set, is appended as it is: a follow-up run's handover document (Handover.Markdown).
	Handover string
	// Mirror, when set, is the project's quality.mirror for {{MIRROR}}: the worker prompt names it instead of guessing the CI mirror (QL-4).
	Mirror string
	// Series, when set, are the project's numbered series a worker reserves numbers of through fanin_reserve (CH-52).
	Series []string
	// Shared, when set, are the project's scope_shared_paths a worker may tighten without owning them (SC-34, SC-36).
	Shared []string
	// ScopeHint adds the block that makes allowed_paths a hint instead of a fence (SCENARIOS SC-59).
	ScopeHint bool
	// RedCauses, when set, are the project's recent red causes, appended after PRRules as one capped section (RC-5).
	RedCauses []Lesson
	// Memory, when set, is appended as it is right after RedCauses: the project's lessons memory (SCENARIOS RC-12).
	Memory string
	// OwnerAnswers, when set, are the owner's recorded scope answers, one "question → answer" line each, appended as a binding block (SCENARIOS SC-28).
	OwnerAnswers []string
	// OwnerNotes are the owner's notes for this run, oldest first, put into the prompt once (SCENARIOS OA-100).
	OwnerNotes []string
	// NonRoutine is the text for {{NON_ROUTINE}}: the question classes a worker asks the owner; a template that uses it needs it set.
	NonRoutine string
}

// ReviewHeading leads the review comment a nudge carries besides its reasons.
const ReviewHeading = "The review comment, to address in the same round:"

// LintHeading leads the lint findings of a fix nudge.
const LintHeading = "Lint findings of the red check (file:line: message (rule)), one per rule and message:"

// LintInstruction follows the lint findings of a fix nudge.
const LintInstruction = "Fix each finding the way its message says; do not disable a rule to make the check pass."

// PRRulesHeading leads the PR rules block of a worker prompt.
const PRRulesHeading = "PR rules of this project:"

// ScopeHintBlock is the block of a worker whose allowed_paths are a hint.
const ScopeHintBlock = "Scope of this project: the task's `allowed_paths` are a hint, not a fence. Change every file the task " +
	"needs, also outside the list, and leave unrelated files alone; the review judges each file outside against the task. " +
	"Never ask to widen the list, never report `blocked` for a file outside it, and skip `widen_paths`: this replaces " +
	"every other line of this prompt that says so. One exception stays fenced: CI, Makefile, lint, check, verify, " +
	"`.claude/` and secret files outside the list, and a shared path you loosen. The push is refused for them; when the " +
	"task needs one, ask with `widen_paths` naming exactly those files. Owner paths and guard paths are still checked at the gate."

// SharedHeading leads the shared-paths block of a worker prompt.
const SharedHeading = "Shared paths of this project (any task may change them, only to tighten them):"

// SharedInstruction follows the shared paths of that block.
const SharedInstruction = "You may change these files without owning them, only in the tightening direction: a count " +
	"equal or lower, a baseline value equal or stricter, an exception line removed, never one added; a loosening " +
	"fails the scope check. On a conflict or a stale value after merging the base, merge the base again and " +
	"recompute the files the way the project's docs say; never ask to widen allowed_paths for them."

// SeriesHeading leads the reserved-numbers block of a worker prompt.
const SeriesHeading = "Numbered series of this project (reserve each number):"

// SeriesInstruction follows the series of the reserved-numbers block.
const SeriesInstruction = "For every new file of one of these series, call `fanin_reserve` with the series and name the " +
	"file with the number it returns. Calling again returns the same number; `further: true` gives another one, for " +
	"a second file of the series. Never take a number from your checkout or from main. The gate " +
	"turns a PR RED whose new numbered file uses a number this task did not reserve."

// SeriesWaitInstruction follows SeriesInstruction: a gapless series red only for lower numbers of other open tasks
// is a wait (SCENARIOS CH-75).
const SeriesWaitInstruction = "When your verify or CI is red only because a number you reserved sits above lower " +
	"reserved numbers that other open tasks have not merged yet (a series the store keeps gapless), that is a wait, " +
	"not a failure: commit, push, and report `blocked` with reason `verify_red_outside_diff` naming the red test. " +
	"fanind parks the task after those tasks and resumes it once they merged; never ask the owner about it."

// OwnerAnswersHeading leads the recorded owner answers of a worker prompt.
const OwnerAnswersHeading = "Owner answers (binding):"

// OwnerAnswersInstruction follows the recorded owner answers.
const OwnerAnswersInstruction = "These answers outrank the task text above: do not ask these questions again and do " +
	"not do what an answer dropped."

// OwnerNoteHeading leads the owner's notes for the run in a worker prompt.
const OwnerNoteHeading = "Note from the owner:"

// OwnerNoteInstruction follows the owner's notes.
const OwnerNoteInstruction = "The owner wrote this for this run after seeing the last one; act on it first."

// InstructionsHeading leads the standing-rules block of a worker prompt.
const InstructionsHeading = "Standing rules of this project:"

const (
	templateDir = "templates"
	partsDir    = "parts"
	maxIncludes = 24
)

var (
	includeRe     = regexp.MustCompile(`\{\{INCLUDE:([a-z-]+)\}\}`)
	placeholderRe = regexp.MustCompile(`\{\{[^{}]*\}\}`)
)

// Render fills the named embedded template.
func Render(name Name, v Vars) (string, error) {
	return render(templates, name, v)
}

func render(fsys fs.FS, name Name, v Vars) (string, error) {
	if name == Worker {
		return renderWorker(fsys, Facts{}, v)
	}
	p, err := readText(fsys, templateDir+"/"+string(name)+".md")
	if err != nil {
		return "", err
	}
	return expand(fsys, name, p, v)
}

// expand resolves the includes and placeholders of template text p and appends the optional blocks of v.
func expand(fsys fs.FS, name Name, p string, v Vars) (string, error) {
	for i := 0; ; i++ {
		m := includeRe.FindStringSubmatch(p)
		if m == nil {
			break
		}
		if i >= maxIncludes {
			return "", fmt.Errorf("%w: %s includes more than %d parts (a cycle?); remove the loop", ErrTemplate, name, maxIncludes)
		}
		part, err := readText(fsys, templateDir+"/"+partsDir+"/"+m[1]+".md")
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		p = strings.ReplaceAll(p, m[0], part)
	}
	if left := unknownPlaceholder(p); left != "" {
		return "", fmt.Errorf("%w: %s in %s; use REPO, BASE, HINT, WORKTREE, BRANCH, PR, MIRROR, NON_ROUTINE, TIMING_RULE or INCLUDE:<part>", ErrPlaceholder, left, name)
	}
	if strings.Contains(p, "{{NON_ROUTINE}}") && v.NonRoutine == "" {
		return "", fmt.Errorf("%w: NON_ROUTINE in %s has no text; set Vars.NonRoutine", ErrPlaceholder, name)
	}
	// Placeholders are gone before the values go in, so a hint is never expanded.
	out := strings.NewReplacer("{{REPO}}", v.Repo, "{{BASE}}", v.Base, "{{HINT}}", v.Hint, "{{WORKTREE}}", v.Worktree,
		"{{BRANCH}}", v.Branch, "{{MIRROR}}", v.Mirror, "{{NON_ROUTINE}}", v.NonRoutine, "{{PR}}", strconv.Itoa(v.PR), timingPlaceholder, TimingRule).Replace(p) + "\n"
	if v.Instructions != "" {
		out += "\n" + InstructionsHeading + "\n" + strings.TrimRight(v.Instructions, "\n") + "\n"
	}
	if v.PRRules != "" {
		out += "\n" + PRRulesHeading + "\n" + strings.TrimRight(v.PRRules, "\n") + "\n"
	}
	if len(v.Series) > 0 {
		out += "\n" + SeriesHeading + "\n"
		for _, sr := range v.Series {
			out += "- `" + sr + "`\n"
		}
		out += SeriesInstruction + "\n" + SeriesWaitInstruction + "\n"
	}
	if len(v.Shared) > 0 {
		out += "\n" + SharedHeading + "\n"
		for _, sp := range v.Shared {
			out += "- `" + sp + "`\n"
		}
		out += SharedInstruction + "\n"
	}
	if len(v.RedCauses) > 0 {
		heading := LessonsHeading
		if name == NudgeFix {
			heading = LessonsHeadingFix
		}
		out += lessonsSection(heading, v.RedCauses)
	}
	if v.Memory != "" {
		out += "\n" + strings.TrimRight(v.Memory, "\n") + "\n"
	}
	if v.Review != "" {
		out += "\n" + ReviewHeading + "\n" + strings.TrimRight(v.Review, "\n") + "\n"
	}
	if v.Log != "" {
		out += "\nFailing checks (digest of the CI log):\n" + fenced(v.Log)
	}
	if v.Lint != "" {
		out += "\n" + LintHeading + "\n" + fenced(v.Lint) + LintInstruction + "\n"
	}
	if len(v.OwnerAnswers) > 0 {
		out += "\n" + OwnerAnswersHeading + "\n"
		for _, a := range v.OwnerAnswers {
			out += "- " + a + "\n"
		}
		out += OwnerAnswersInstruction + "\n"
	}
	if len(v.OwnerNotes) > 0 {
		out += "\n" + OwnerNoteHeading + "\n"
		for _, n := range v.OwnerNotes {
			out += fenced(n)
		}
		out += OwnerNoteInstruction + "\n"
	}
	if v.Lessons != "" {
		out += "\n" + strings.TrimRight(v.Lessons, "\n") + "\n"
	}
	if v.ScopeHint {
		out += "\n" + ScopeHintBlock + "\n"
	}
	if v.Handover != "" {
		out += "\n" + strings.TrimRight(v.Handover, "\n") + "\n"
	}
	return out, nil
}

// fenced wraps s in a code fence it cannot close, ending in a newline.
func fenced(s string) string {
	fence := "```"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	return fence + "\n" + strings.TrimRight(s, "\n") + "\n" + fence + "\n"
}

func unknownPlaceholder(p string) string {
	for _, m := range placeholderRe.FindAllString(p, -1) {
		switch m {
		case "{{REPO}}", "{{BASE}}", "{{HINT}}", "{{WORKTREE}}", "{{BRANCH}}", "{{PR}}", "{{MIRROR}}", "{{NON_ROUTINE}}",
			timingPlaceholder:
		default:
			return m
		}
	}
	return ""
}

// readText returns the file without its trailing newlines.
func readText(fsys fs.FS, path string) (string, error) {
	b, err := fs.ReadFile(fsys, path)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %w; ship the file under internal/prompt", ErrTemplate, path, err)
	}
	return strings.TrimRight(string(b), "\n"), nil
}
