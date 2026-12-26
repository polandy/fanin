package github

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/forge"
)

// botFields are the fields BotPRs reads of each open PR.
const botFields = "number,author,baseRefName,autoMergeRequest"

// flagRepo names the repo of a gh call.
const flagRepo = "--repo"

// methodFlags are gh's flags of the merge methods.
var methodFlags = map[forge.MergeMethod]string{
	forge.MethodSquash: "--squash", forge.MethodMerge: "--merge", forge.MethodRebase: "--rebase",
}

type botJSON struct {
	Number int    `json:"number"`
	Base   string `json:"baseRefName"`
	Author *struct {
		IsBot *bool `json:"is_bot"`
	} `json:"author"`
	Auto *struct {
		Method   string  `json:"mergeMethod"`
		Headline *string `json:"commitHeadline"`
		Body     *string `json:"commitBody"`
	} `json:"autoMergeRequest"`
}

// BotPRs lists the open pull requests of repo a GitHub App opened, with their auto-merge setting; an entry without
// its number, base or author, or with an unknown merge method, is forge.ErrUnreadable.
func (c *Client) BotPRs(ctx context.Context, repo string) ([]forge.BotPR, error) {
	out, err := c.gh(ctx, nil, "pr", "list", flagRepo, repo, "--state", "open", "--limit", strconv.Itoa(ListLimit),
		"--json", botFields)
	if err != nil {
		return nil, err
	}
	var raws []botJSON
	if err := decodeStrict(out, &raws); err != nil {
		return nil, fmt.Errorf("%w: gh pr list %s: %w", forge.ErrUnreadable, repo, err)
	}
	prs := []forge.BotPR{}
	for _, r := range raws {
		if r.Number <= 0 || r.Base == "" || r.Author == nil || r.Author.IsBot == nil {
			return nil, fmt.Errorf("%w: gh pr list %s: PR %d base %q without a number, base or author", forge.ErrUnreadable,
				repo, r.Number, r.Base)
		}
		if !*r.Author.IsBot {
			continue
		}
		pr := forge.BotPR{Number: r.Number, BaseBranch: r.Base}
		if r.Auto != nil {
			method := forge.MergeMethod(r.Auto.Method)
			if _, ok := methodFlags[method]; !ok {
				return nil, fmt.Errorf("%w: %s#%d auto-merge method %q", forge.ErrUnreadable, repo, r.Number, r.Auto.Method)
			}
			pr.Auto = &forge.AutoMerge{Method: method, Subject: r.Auto.Headline, Body: r.Auto.Body}
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

// DisableAutoMerge switches auto-merge off on PR number.
func (c *Client) DisableAutoMerge(ctx context.Context, repo string, number int) error {
	if repo == "" || number <= 0 {
		return fmt.Errorf("%w: disable auto-merge of repo %q PR %d; set both", forge.ErrInvalidRequest, repo, number)
	}
	_, err := c.ghWrite(ctx, nil, "pr", "merge", strconv.Itoa(number), flagRepo, repo, "--disable-auto")
	return err
}

// RestoreAutoMerge sets am on PR number; gh merges at once when the PR's requirements are already met. It binds no
// head, as the setting it restores did not.
func (c *Client) RestoreAutoMerge(ctx context.Context, repo string, number int, am forge.AutoMerge) error {
	flag, ok := methodFlags[am.Method]
	if repo == "" || number <= 0 || !ok {
		return fmt.Errorf("%w: restore auto-merge of repo %q PR %d method %q; set all three", forge.ErrInvalidRequest,
			repo, number, am.Method)
	}
	args := []string{"pr", "merge", strconv.Itoa(number), flagRepo, repo, flag, "--auto"}
	if am.Subject != nil {
		args = append(args, "--subject", *am.Subject)
	}
	if am.Body != nil {
		args = append(args, "--body", *am.Body)
	}
	_, err := c.ghWrite(ctx, nil, args...)
	return err
}
