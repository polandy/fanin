package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// StatusesQuery reads the posted statuses of one commit, the newest of each context; the answer has no pages.
const StatusesQuery = `query($owner: String!, $name: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) { ... on Commit { status { contexts { __typename context state createdAt description } } } }
  }
}`

type statusesJSON struct {
	Data struct {
		Repository *struct {
			Object *struct {
				Status *struct {
					Contexts []checkJSON `json:"contexts"`
				} `json:"status"`
			} `json:"object"`
		} `json:"repository"`
	} `json:"data"`
}

// describeStatuses replaces each posted status of an open pr by the one read from its head commit: gh pr view leaves
// out the description, which tells an old review status from a new one (SCENARIOS OC-84). A status the commit does not
// have is forge.ErrUnreadable.
func (c *Client) describeStatuses(ctx context.Context, pr forge.PR) error {
	posted := func(ch forge.Check) bool { return !ch.CheckRun && !ch.Expected }
	if pr.State != forge.StateOpen || !slices.ContainsFunc(pr.Checks, posted) {
		return nil
	}
	read, err := c.statuses(ctx, pr.Repo, pr.HeadSHA)
	if err != nil {
		return fmt.Errorf("status descriptions of %s#%d: %w", pr.Repo, pr.Number, err)
	}
	for i, ch := range pr.Checks {
		if !posted(ch) {
			continue
		}
		at := slices.IndexFunc(read, func(s forge.Check) bool { return posted(s) && s.Name == ch.Name })
		if at < 0 {
			return fmt.Errorf("%w: %s#%d: status %q is not on its head commit %s", forge.ErrUnreadable, pr.Repo, pr.Number,
				ch.Name, pr.HeadSHA)
		}
		pr.Checks[i] = read[at]
	}
	return nil
}

// statuses reads the posted statuses of commit sha.
func (c *Client) statuses(ctx context.Context, repo, sha string) ([]forge.Check, error) {
	owner, name, _ := strings.Cut(repo, "/")
	out, err := c.gh(ctx, nil, cmdAPI, "graphql", "-f", "query="+StatusesQuery, "-f", "owner="+owner, "-f", "name="+name,
		"-f", "oid="+sha)
	if err != nil {
		return nil, err
	}
	var raw statusesJSON
	err = decodeStrict(out, &raw)
	if repoRef := raw.Data.Repository; err == nil && (repoRef == nil || repoRef.Object == nil ||
		repoRef.Object.Status == nil) {
		err = errors.New("answer without the statuses of the commit")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: statuses of %s@%s: %w", forge.ErrUnreadable, repo, sha, err)
	}
	var checks []forge.Check
	for i, rc := range raw.Data.Repository.Object.Status.Contexts {
		ch, err := convertCheck(rc)
		if err != nil {
			return nil, fmt.Errorf("%w: %s@%s status %d: %w", forge.ErrUnreadable, repo, sha, i, err)
		}
		checks = append(checks, ch)
	}
	return checks, nil
}
