package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/verify"
)

// verifySummaryMax caps the description of a posted verify entry status.
const verifySummaryMax = 140

// postVerify posts the verify outcomes book holds for view's head, one fanin/verify/<name> status per entry, and
// returns view with them among its checks (SCENARIOS GT-14). A nil book posts nothing.
func postVerify(ctx context.Context, client forge.Forge, book *verify.Book, project, repo string, view forge.PR) (
	forge.PR, error) {
	if book == nil || view.HeadSHA == "" {
		return view, nil
	}
	steps := book.Unposted(project, view.HeadSHA)
	if len(steps) == 0 {
		return view, nil
	}
	for _, st := range steps {
		desc := forge.DefaultScrubber().Scrub(forge.Redact(st.Summary))
		if len(desc) > verifySummaryMax {
			desc = strings.ToValidUTF8(desc[:verifySummaryMax], "")
		}
		name := gate.VerifyEntryPrefix + st.Name
		if err := client.PostStatus(ctx, forge.Status{Repo: repo, SHA: view.HeadSHA, Context: name, State: st.State,
			Description: desc}); err != nil {
			return view, fmt.Errorf("post %s on %s#%d head %s: %w", name, repo, view.Number, view.HeadSHA, err)
		}
		view.Checks = append(view.Checks, forge.Check{Name: name, State: forge.CheckState(st.State), Description: desc})
	}
	book.MarkPosted(project, view.HeadSHA)
	return view, nil
}

// mergeGuarded posts the head's verify outcomes, stops a head with a failed verify entry or a required context
// without success before any merge call, and names the missing contexts of a merge the forge refuses by its base
// branch policy (SCENARIOS GT-14 to GT-16). It never force-merges and never touches branch protection.
func mergeGuarded(ctx context.Context, client forge.Forge, book *verify.Book, project string, view forge.PR,
	req forge.MergeRequest) error {
	view, err := postVerify(ctx, client, book, project, req.Repo, view)
	if err != nil {
		return err
	}
	missing, err := missingOn(ctx, client, req.Repo, view)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return checksMissing(req, missing, nil)
	}
	err = client.SquashMerge(ctx, req)
	if !errors.Is(err, forge.ErrMergePolicy) {
		return err
	}
	again, rerr := client.PR(ctx, req.Repo, req.Number)
	if rerr != nil {
		return err
	}
	if missing, rerr = missingOn(ctx, client, req.Repo, again); rerr != nil || len(missing) == 0 {
		return err
	}
	return checksMissing(req, missing, err)
}

// missingOn lists the failed verify entries of view's head and the required contexts of its base without a
// successful status; a forge without required contexts adds none, an unreadable protection is an error.
func missingOn(ctx context.Context, client forge.Forge, repo string, view forge.PR) ([]string, error) {
	var out []string
	for _, c := range view.Checks {
		if strings.HasPrefix(c.Name, gate.VerifyEntryPrefix) && c.State != forge.CheckSuccess {
			out = append(out, c.Name)
		}
	}
	rc, ok := client.(forge.RequiredContexts)
	if !ok {
		return out, nil
	}
	required, err := rc.RequiredContexts(ctx, repo, view.BaseBranch)
	if err != nil {
		return nil, fmt.Errorf("read the required status checks of %s %s before the merge: %w; fanin does not "+
			"merge without them", repo, view.BaseBranch, err)
	}
	for _, m := range forge.MissingContexts(required, view.Checks) {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out, nil
}

// checksMissing is the ErrChecksMissing of req naming missing; refused is the forge's refusal, if any.
func checksMissing(req forge.MergeRequest, missing []string, refused error) error {
	err := fmt.Errorf("%w: %s#%d head %s: %s", forge.ErrChecksMissing,
		req.Repo, req.Number, req.HeadSHA, strings.Join(missing, ", "))
	if refused != nil {
		// Not wrapped: a policy refusal would re-gate first; the owner is asked at once (GT-16).
		return fmt.Errorf("%w (forge refused: %s)", err, refused.Error())
	}
	return err
}
