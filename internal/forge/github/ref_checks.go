package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// RefChecksMaxPages is the most pages of BranchChecksPage checks RefChecks reads; more is forge.ErrUnreadable.
const RefChecksMaxPages = 10

// RefChecksQuery reads one page of the check runs and statuses on one commit, each run with the branch it ran for.
var RefChecksQuery = fmt.Sprintf(`query($owner: String!, $name: String!, $oid: GitObjectID!, $after: String) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) { ... on Commit { oid statusCheckRollup {
      contexts(first: %d, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          __typename
          ... on CheckRun {
            name checkSuite { branch { name } workflowRun { workflow { name } } }
            status conclusion startedAt completedAt detailsUrl
          }
          ... on StatusContext { context state createdAt description }
        }
      }
    } } }
  }
}`, BranchChecksPage)

type refChecksJSON struct {
	Data struct {
		Repository *struct {
			Object *struct {
				OID    string `json:"oid"`
				Rollup *struct {
					Contexts refContextsJSON `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"object"`
		} `json:"repository"`
	} `json:"data"`
}

type refContextsJSON struct {
	Total    int `json:"totalCount"`
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []checkJSON `json:"nodes"`
}

// RefChecks reads every check on commit sha with the branch its run was for (SCENARIOS MG-53).
func (c *Client) RefChecks(ctx context.Context, repo, sha string) ([]forge.RefCheck, error) {
	if err := checkCommit(repo, sha); err != nil {
		return nil, err
	}
	what := repo + "@" + sha
	var checks []forge.RefCheck
	after := ""
	for range RefChecksMaxPages {
		page, err := c.refChecksPage(ctx, repo, sha, after)
		if err != nil {
			return nil, err
		}
		for _, rc := range page.Nodes {
			ch, err := convertCheck(rc)
			if err != nil {
				return nil, fmt.Errorf("%w: %s check %d: %w", forge.ErrUnreadable, what, len(checks), err)
			}
			checks = append(checks, forge.RefCheck{Check: ch, Ref: checkRef(rc)})
		}
		after = page.PageInfo.EndCursor
		switch {
		case page.PageInfo.HasNextPage && after == "":
			return nil, fmt.Errorf("%w: checks of %s: a further page without a cursor", forge.ErrUnreadable, what)
		case page.PageInfo.HasNextPage:
			continue
		case len(checks) != page.Total:
			return nil, fmt.Errorf("%w: checks of %s: read %d of %d", forge.ErrUnreadable, what, len(checks), page.Total)
		}
		return forge.LatestPerRef(checks), nil
	}
	return nil, fmt.Errorf("%w: %s has more than %d checks", forge.ErrUnreadable, what, RefChecksMaxPages*BranchChecksPage)
}

// refChecksPage reads the page of checks behind the cursor after, empty for the first; no rollup is an empty page.
func (c *Client) refChecksPage(ctx context.Context, repo, sha, after string) (refContextsJSON, error) {
	owner, name, _ := strings.Cut(repo, "/")
	args := []string{cmdAPI, "graphql", "-f", "query=" + RefChecksQuery, "-f", "owner=" + owner, "-f", "name=" + name,
		"-f", "oid=" + sha}
	if after != "" {
		args = append(args, "-f", "after="+after)
	}
	out, err := c.gh(ctx, nil, args...)
	if err != nil {
		return refContextsJSON{}, err
	}
	var raw refChecksJSON
	if err := decodeStrict(out, &raw); err != nil {
		return refContextsJSON{}, fmt.Errorf("%w: checks of %s@%s: %w", forge.ErrUnreadable, repo, sha, err)
	}
	if raw.Data.Repository == nil {
		return refContextsJSON{}, fmt.Errorf("%w: checks of %s@%s: answer without a repository", forge.ErrUnreadable,
			repo, sha)
	}
	object := raw.Data.Repository.Object
	switch {
	case object == nil:
		return refContextsJSON{}, fmt.Errorf("%w: commit %s of %s; push it first", forge.ErrNotFound, sha, repo)
	case object.OID != sha:
		return refContextsJSON{}, fmt.Errorf("%w: checks of %s@%s: answer for commit %q", forge.ErrUnreadable, repo, sha,
			object.OID)
	case object.Rollup == nil:
		return refContextsJSON{}, nil
	}
	return object.Rollup.Contexts, nil
}

// checkRef is the branch a check run's suite ran for.
func checkRef(rc checkJSON) string {
	if rc.CheckSuite == nil || rc.CheckSuite.Branch == nil {
		return ""
	}
	return rc.CheckSuite.Branch.Name
}

type gitCommitJSON struct {
	SHA  string `json:"sha"`
	Tree struct {
		SHA string `json:"sha"`
	} `json:"tree"`
}

// CommitTree reads the tree id of commit sha (SCENARIOS MG-53).
func (c *Client) CommitTree(ctx context.Context, repo, sha string) (string, error) {
	if err := checkCommit(repo, sha); err != nil {
		return "", err
	}
	out, err := c.gh(ctx, nil, cmdAPI, fmt.Sprintf("repos/%s/git/commits/%s", repo, sha))
	if err != nil {
		return "", err
	}
	var raw gitCommitJSON
	if err := decodeStrict(out, &raw); err != nil {
		return "", fmt.Errorf("%w: commit %s of %s: %w", forge.ErrUnreadable, sha, repo, err)
	}
	if raw.SHA != sha || !forge.IsCommitID(raw.Tree.SHA) {
		return "", fmt.Errorf("%w: commit %s of %s: answer for %q with tree %q", forge.ErrUnreadable, sha, repo, raw.SHA,
			raw.Tree.SHA)
	}
	return raw.Tree.SHA, nil
}

// checkCommit refuses a repo without an owner and a name that is no full commit id.
func checkCommit(repo, sha string) error {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || !forge.IsCommitID(sha) {
		return fmt.Errorf("%w: commit %q of repo %q; pass owner/name and a full commit id", forge.ErrInvalidRequest, sha,
			repo)
	}
	return nil
}
