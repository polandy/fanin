package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
)

// MirrorCheck names the synthetic check a mirror run is in the gate's verdict.
const MirrorCheck = "fanin/mirror"

// VerifyEntryPrefix leads the commit status fanind posts per verify entry on a head (SCENARIOS GT-14).
const VerifyEntryPrefix = VerifyContext + "/"

// MirrorLogMax caps the mirror log carried in a RED reason.
const MirrorLogMax = 2000

// MirrorResult is the outcome of one mirror run: Passed, or the end of its output.
type MirrorResult struct {
	Passed bool
	Log    string
}

// Mirror runs a project's CI mirror on the head of a PR. An error means the mirror could not run (checkout,
// timeout, missing command); it is never a verdict (SCENARIOS GT-12).
type Mirror interface {
	Run(ctx context.Context, repo string, number int, head string) (MirrorResult, error)
}

// readGiteaMirror judges a Gitea PR by the mirror run on its head instead of the forge's checks (SCENARIOS GT-11).
// Only the review, scope and verify statuses are read from the forge; a PR that cannot merge runs no mirror.
func readGiteaMirror(ctx context.Context, r Reader, t Target) (Result, string, error) {
	pr, err := r.PR(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, "", fmt.Errorf("%w: PR %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	if pr.State != forge.StateOpen || pr.BaseBranch != t.Base || pr.Mergeable == forge.MergeableConflicted {
		pr.Checks = nil
		return Gitea(pr, t), pr.HeadSHA, nil
	}
	run, err := t.Mirror.Run(ctx, t.Repo, t.Number, pr.HeadSHA)
	if err != nil {
		return Result{}, "", fmt.Errorf("%w: mirror of %s#%d on %s: %w", ErrUnreadable, t.Repo, t.Number, pr.HeadSHA, err)
	}
	mirror := forge.Check{Name: MirrorCheck, State: forge.CheckSuccess}
	if !run.Passed {
		mirror.State = forge.CheckFailure
	}
	checks := []forge.Check{mirror}
	for _, c := range pr.Checks {
		if c.Name == ReviewContext || c.Name == scope.Context || c.Name == VerifyContext || c.Name == ClashContext {
			checks = append(checks, c)
		}
	}
	pr.Checks, t.Required = checks, nil
	res := GitHub(pr, t)
	if res.Verdict == Red && !run.Passed {
		res.Reasons = append(res.Reasons, "mirror log: "+tail(strings.TrimSpace(run.Log), MirrorLogMax))
	}
	return res, pr.HeadSHA, nil
}

// tail is the last n bytes of s.
func tail(s string, n int) string {
	return runtime.CutTail(s, n)
}
