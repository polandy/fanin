package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
)

// Owner-decision issues carry this label; the picker skips the items they name (SCENARIOS PK-10).
const (
	ownerLabel      = "needs-owner"
	ownerIssueLimit = 1000
	headsPrefix     = "refs/heads/"
)

// authed is a forge client that adds its token to a gh command of the caller's own.
type authed interface{ Authed(runtime.Cmd) runtime.Cmd }

// pickReads answers the picker's reads from the forge and the remote of the project's checkout.
type pickReads struct {
	forges *forges
	runner runtime.Runner
}

var _ pick.Reads = pickReads{}

// Taken reads the open PRs, the remote branches and, on GitHub, the open owner-decision issues. Gitea has no
// issue read in the forge seam, as before the model picker never read them there.
func (r pickReads) Taken(ctx context.Context, req pick.Request) (pick.Taken, error) {
	p := config.Project{Name: req.Project, Path: req.Dir}
	client, _, err := r.forges.res.For(req.Project)
	if err != nil {
		return pick.Taken{}, err
	}
	repo, err := r.forges.repo(ctx, p)
	if err != nil {
		return pick.Taken{}, err
	}
	prs, err := client.ListOpen(ctx, repo)
	if err != nil {
		return pick.Taken{}, fmt.Errorf("list the open PRs of %s: %w", repo, err)
	}
	var t pick.Taken
	for _, pr := range prs {
		t.PRs = append(t.PRs, pr.HeadBranch, pr.Title)
	}
	if t.Branches, err = r.branches(ctx, req.Dir); err != nil {
		return pick.Taken{}, err
	}
	if req.Forge == pick.ForgeGitHub {
		if t.OwnerIssues, err = r.ownerIssues(ctx, client, repo); err != nil {
			return pick.Taken{}, err
		}
	}
	return t, nil
}

func (r pickReads) branches(ctx context.Context, dir string) ([]string, error) {
	res, err := r.runner.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", dir, "ls-remote", "--heads", "origin"},
		Timeout: runtime.ForgeTimeout})
	if err != nil {
		return nil, fmt.Errorf("list the remote branches of %s: %w; check the origin remote", dir, err)
	}
	var names []string
	for line := range strings.Lines(string(res.Stdout)) {
		if _, ref, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			names = append(names, strings.TrimPrefix(ref, headsPrefix))
		}
	}
	return names, nil
}

func (r pickReads) ownerIssues(ctx context.Context, client forge.Forge, repo string) ([]string, error) {
	cmd := runtime.Cmd{Argv: []string{"gh", "issue", "list", "--repo", repo, "--state", "open",
		"--label", ownerLabel, "--limit", strconv.Itoa(ownerIssueLimit), "--json", "title"}, Timeout: runtime.ForgeTimeout}
	if a, ok := client.(authed); ok {
		cmd = a.Authed(cmd)
	}
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("list the open %s issues of %s: %w", ownerLabel, repo, forge.RedactError(err))
	}
	var issues []struct {
		Title string `json:"title"`
	}
	dec := json.NewDecoder(bytes.NewReader(res.Stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&issues); err != nil {
		return nil, fmt.Errorf("%w: gh issue list %s: %w", forge.ErrUnreadable, repo, err)
	}
	titles := make([]string, 0, len(issues))
	for _, i := range issues {
		titles = append(titles, i.Title)
	}
	return titles, nil
}
