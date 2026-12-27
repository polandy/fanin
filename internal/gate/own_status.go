package gate

import (
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// OwnPrefix leads the name of every commit status fanind posts on a PR head.
const OwnPrefix = "fanin/"

// ImpostorNote follows the name of a check run that is named like a status of fanind's own (SCENARIOS GH-114).
const ImpostorNote = " (a check run, not fanin's status; rename the job)"

// The descriptions of the ready fanin/review statuses of a fanind that took any PR comment for the review; the second
// is a prefix.
const (
	unmarkedReady = "ready"
	unmarkedCarry = "ready: only merges the base into reviewed head "
)

// OwnChecks returns checks with every check run named like a status of fanind's own as a failed check of another name:
// any workflow or app can post one, so it never counts as that status and keeps the PR red (SCENARIOS GH-114).
func OwnChecks(checks []forge.Check) []forge.Check {
	out := slices.Clone(checks)
	for i, c := range out {
		if c.CheckRun && strings.HasPrefix(c.Name, OwnPrefix) {
			out[i].Name, out[i].State, out[i].Queued = c.Name+ImpostorNote, forge.CheckFailure, false
		}
	}
	return out
}

// IsReview reports whether c is a fanin/review status that counts: posted as a status and not Unmarked.
func IsReview(c forge.Check) bool {
	return c.Name == ReviewContext && !c.CheckRun && !c.Expected && !Unmarked(c)
}

// Unmarked reports whether c is a ready fanin/review status from before a review had to prove its comment; its head is
// reviewed again (SCENARIOS OC-84).
func Unmarked(c forge.Check) bool {
	return c.Name == ReviewContext && !c.CheckRun && c.State == forge.CheckSuccess &&
		(c.Description == unmarkedReady || strings.HasPrefix(c.Description, unmarkedCarry))
}
