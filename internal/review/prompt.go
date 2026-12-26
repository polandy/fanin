package review

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// routineRule keeps a reviewer from asking the owner about a routine choice.
var routineRule = "Ask the owner nothing about a routine choice (design, UI, wording, scope detail, implementation): " +
	"decide it with your own recommendation and state the decision and why in the verdict comment. Only a question where " +
	faninmcp.NonRoutineText() + " is the owner's.\n"

// TimingNotReady is the review's verdict on a fix that breaks prompt.TimingRule (SCENARIOS QL-40).
const TimingNotReady = "A PR that fixes a failing or timing-dependent test is not ready when the fix only loosens " +
	"timing instead of adding a seam the test asserts on, or when its description lacks a `" + prompt.RootCauseLabel +
	"` section that names the cause rather than the symptom. Such a finding is of the kind `" +
	string(model.ImpactWeakenedGuard) + "`."

// NumbersNotFollowUp tells the review that fanind checks the PR body's migration, ADR and scenario numbers against
// the diff before the review, so a mismatch is never a follow-up task (SCENARIOS PH-20).
const NumbersNotFollowUp = "fanind has already checked the migration files, migration and ADR numbers and scenario ids " +
	"the PR description names against the diff, and the duplicate series numbers after a merge of the base; file no " +
	"follow-up for such a number mismatch."

// timingRule is the timing rule as the review run reads it.
var timingRule = prompt.TimingRule + " " + TimingNotReady + "\n"

// Prompt is the review run's prompt: the skill with the PR number, then fanin's rules for the run.
func Prompt(skill string, pr forge.PR) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d\n\n", skill, pr.Number)
	fmt.Fprintf(&b, "fanin rules for this run: review only. The current directory is head %s of branch %s, "+
		"checked out detached.\n", pr.HeadSHA, pr.HeadBranch)
	fmt.Fprintf(&b, "Post the verdict comment as the skill says: first line `## %s`, last line `%s: %s` or `%s: %s`.\n",
		CommentMark, VerdictLabel, Ready, VerdictLabel, NotReady)
	b.WriteString(descriptionNote(pr))
	b.WriteString(findingsInstruction)
	b.WriteString(blockersInstruction)
	b.WriteString("For the skill's sections: skip the fix step (report findings, fix none), do not run make ci, " +
		"skip the CI status and branch freshness sections.\n")
	b.WriteString(routineRule)
	b.WriteString(timingRule)
	b.WriteString(NumbersNotFollowUp + "\n")
	fmt.Fprintf(&b, "Change nothing: no commits, no pushes, no merge of %s into the branch, no CI re-runs, "+
		"no other worktrees.\n", pr.BaseBranch)
	return b.String()
}

// Fingerprint names the title and body of pr, so a later read tells whether the description changed (OC-30).
func Fingerprint(pr forge.PR) string {
	sum := sha256.Sum256([]byte(pr.Title + "\x00" + pr.Body))
	return hex.EncodeToString(sum[:])
}

// descriptionNote gives the run the PR title and body as read now and the class of a blocker that rests on them.
func descriptionNote(pr forge.PR) string {
	return fmt.Sprintf("The PR title and body as of this review (read live; judge these, not an earlier copy):\n"+
		"Title: %s\nBody:\n%s\n"+
		"A blocker that rests only on this title or body text has class `%s`: the worker edits the description, "+
		"the owner is not asked.\n", pr.Title, pr.Body, model.BlockerDescription)
}
