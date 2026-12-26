package prompt

import (
	"fmt"
	"strings"
)

// The texts of a handover section that has nothing recorded (spec: docs/dev/spec/handover.md).
const (
	NoState  = "No progress was reported."
	NoneOpen = "Nothing recorded."
	NoBranch = "Not recorded; find the run's branch with `git branch` and `git worktree list`."
	// NoWorktree is the worktree section of a run that had no prepared worktree.
	NoWorktree = "Not recorded; find the run's worktree with `git worktree list`."
	NoErrors   = "None recorded."
	NoTail     = "Not recorded."
	// NoCommits is the commits section of a branch with no commit past the base.
	NoCommits = "No commit past the base branch."
	NoPR      = "No pull request recorded."
	// NoReview is the review section of a task with no red review.
	NoReview     = "No open review findings."
	NoFailedStep = "No failed verify step since the last green one."
	// NoAnswers is the answers section of a task whose workers got no answer yet.
	NoAnswers = "No answers recorded."
	// AnswersSettled leads the answers section when it lists any.
	AnswersSettled = "These questions were asked by earlier runs of this task and answered. An answered question is " +
		"settled: do not ask it again, act on the answer."
)

// minFence is the shortest Markdown code fence.
const minFence = 3

// Handover is what a spent run leaves its follow-up run (concept C-BUDGET).
type Handover struct {
	// FromRun is the number of the spent run; Reason says why it ended.
	FromRun int
	Reason  string
	// State is the spent run's last progress or report.
	State string
	Open  []string
	// Answers are the owner's answers to the questions the task's workers asked, oldest first, one line each.
	Answers []string
	Branch  string
	// Worktree is the prepared worktree the fresh run starts in.
	Worktree string
	// Errors are the latest failures, stalls and red verdicts of the task's earlier runs, oldest first.
	Errors []string
	Tail   string
	// Commits are the branch's commits past the base, newest first; DiffStat is their diff stat.
	Commits  []string
	DiffStat string
	// PR is the task's pull request and its checks, one line each.
	PR []string
	// Review is the text of the task's open review findings.
	Review string
	// FailedStep is the verify step that failed last, unless a later verify passed.
	FailedStep string
	// Failures is the digest of the PR's failed CI log: failing tests and their assertion lines; "" leaves the
	// section out.
	Failures string
	// Merge names what the branch's last merge commit dropped or left conflicted; "" leaves the section out.
	Merge string
}

// Markdown renders the handover in the fixed format of docs/dev/spec/handover.md.
func (h Handover) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Handover from run %d\n\n", h.FromRun)
	fmt.Fprintf(&b, "Run %d of this task ended: %s. You are its fresh run: carry on from this state on the same "+
		"branch and do not start over.\n\n", h.FromRun, h.Reason)
	fmt.Fprintf(&b, "### State\n\n%s\n\n", or(h.State, NoState))
	fmt.Fprintf(&b, "### Open\n\n%s\n\n", list(h.Open, NoneOpen))
	if len(h.Answers) == 0 {
		fmt.Fprintf(&b, "### Answers of the owner\n\n%s\n\n", NoAnswers)
	} else {
		fmt.Fprintf(&b, "### Answers of the owner\n\n%s\n\n%s\n\n", AnswersSettled, list(h.Answers, NoAnswers))
	}
	branch := NoBranch
	if h.Branch != "" {
		branch = "`" + h.Branch + "`"
	}
	fmt.Fprintf(&b, "### Branch\n\n%s\n\n", branch)
	fmt.Fprintf(&b, "### Commits\n\n%s\n\n", list(h.Commits, NoCommits))
	if stat := strings.TrimRight(h.DiffStat, "\n"); stat != "" {
		b.WriteString(block(stat) + "\n")
	}
	fmt.Fprintf(&b, "### Pull request\n\n%s\n\n", list(h.PR, NoPR))
	review := NoReview
	if r := strings.TrimRight(h.Review, "\n"); strings.TrimSpace(r) != "" {
		review = strings.TrimSuffix(block(r), "\n")
	}
	if f := strings.TrimRight(h.Failures, "\n"); strings.TrimSpace(f) != "" {
		fmt.Fprintf(&b, "### Failed CI log\n\n%s\n", block(f))
	}
	if m := strings.TrimRight(h.Merge, "\n"); strings.TrimSpace(m) != "" {
		fmt.Fprintf(&b, "### Last merge commit\n\n%s\n", block(m))
	}
	fmt.Fprintf(&b, "### Review findings\n\n%s\n\n", review)
	fmt.Fprintf(&b, "### Last failing step\n\n%s\n\n", or(h.FailedStep, NoFailedStep))
	tree := NoWorktree
	if h.Worktree != "" {
		tree = "`" + h.Worktree + "`"
	}
	fmt.Fprintf(&b, "### Worktree\n\n%s\n\n", tree)
	fmt.Fprintf(&b, "### Last errors\n\n%s\n\n", list(h.Errors, NoErrors))
	b.WriteString("### Tail\n\n")
	if tail := strings.TrimRight(h.Tail, "\n"); tail == "" {
		b.WriteString(NoTail + "\n")
	} else {
		b.WriteString(block(tail))
	}
	return b.String()
}

// block fences text as a text code block that ends in a newline.
func block(text string) string {
	f := fence(text)
	return fmt.Sprintf("%stext\n%s\n%s\n", f, text, f)
}

func or(s, empty string) string {
	if s = strings.TrimSpace(s); s == "" {
		return empty
	}
	return s
}

func list(items []string, empty string) string {
	if len(items) == 0 {
		return "- " + empty
	}
	return "- " + strings.Join(items, "\n- ")
}

// fence is a backtick fence longer than any backtick run in text, so the tail cannot close it.
func fence(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return strings.Repeat("`", max(minFence, longest+1))
}
