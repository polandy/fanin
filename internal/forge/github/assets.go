package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/polandy/fanin/internal/forge"
)

// RawHost serves the files of a commit; PushAssets answers URLs on it, pinned to the new commit.
const RawHost = "https://raw.githubusercontent.com"

// assetMode is the git mode of a plain file.
const assetMode = "100644"

var _ forge.AssetHost = (*Client)(nil)

type shaJSON struct {
	SHA string `json:"sha"`
}

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// PushAssets adds the files to req.Branch in one commit through the git data API, creating the branch when it is
// missing, and answers each file's raw URL at that commit (SCENARIOS AF-6).
func (c *Client) PushAssets(ctx context.Context, req forge.AssetsRequest) (forge.AssetsResult, error) {
	if req.Repo == "" || req.Branch == "" || len(req.Files) == 0 {
		return forge.AssetsResult{}, fmt.Errorf("%w: assets of repo %q branch %q with %d files; set all three",
			forge.ErrInvalidRequest, req.Repo, req.Branch, len(req.Files))
	}
	parent, baseTree, err := c.branchTip(ctx, req.Repo, req.Branch)
	if err != nil {
		return forge.AssetsResult{}, err
	}
	entries := make([]treeEntry, 0, len(req.Files))
	for _, f := range req.Files {
		sha, err := c.post(ctx, "repos/"+req.Repo+"/git/blobs", map[string]string{
			"content": base64.StdEncoding.EncodeToString(f.Data), "encoding": "base64"})
		if err != nil {
			return forge.AssetsResult{}, fmt.Errorf("forge: blob of %s for %s %s: %w", f.Name, req.Repo, req.Branch, err)
		}
		entries = append(entries, treeEntry{Path: f.Name, Mode: assetMode, Type: "blob", SHA: sha})
	}
	tree := map[string]any{"tree": entries}
	if baseTree != "" {
		tree["base_tree"] = baseTree
	}
	treeSHA, err := c.post(ctx, "repos/"+req.Repo+"/git/trees", tree)
	if err != nil {
		return forge.AssetsResult{}, fmt.Errorf("forge: tree for %s %s: %w", req.Repo, req.Branch, err)
	}
	parents := []string{}
	if parent != "" {
		parents = append(parents, parent)
	}
	commit, err := c.post(ctx, "repos/"+req.Repo+"/git/commits",
		map[string]any{"message": req.Message, "tree": treeSHA, "parents": parents})
	if err != nil {
		return forge.AssetsResult{}, fmt.Errorf("forge: commit for %s %s: %w", req.Repo, req.Branch, err)
	}
	if err := c.moveRef(ctx, req.Repo, req.Branch, commit, parent == ""); err != nil {
		return forge.AssetsResult{}, err
	}
	urls := make([]string, len(req.Files))
	for i, f := range req.Files {
		urls[i] = fmt.Sprintf("%s/%s/%s/%s", RawHost, req.Repo, commit, url.PathEscape(f.Name))
	}
	return forge.AssetsResult{Commit: commit, URLs: urls}, nil
}

// branchTip reads the head commit of branch and its tree; a missing branch is two empty strings.
func (c *Client) branchTip(ctx context.Context, repo, branch string) (string, string, error) {
	out, err := c.gh(ctx, nil, "api", "repos/"+repo+"/git/ref/heads/"+branch)
	if errors.Is(err, forge.ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("forge: read branch %s of %s: %w", branch, repo, err)
	}
	var ref struct {
		Object shaJSON `json:"object"`
	}
	tip, err := readSHA(out, &ref, func() string { return ref.Object.SHA }, "branch "+branch+" of "+repo)
	if err != nil {
		return "", "", err
	}
	out, err = c.gh(ctx, nil, "api", "repos/"+repo+"/git/commits/"+tip)
	if err != nil {
		return "", "", fmt.Errorf("forge: read commit %s of %s: %w", tip, repo, err)
	}
	var commit struct {
		Tree shaJSON `json:"tree"`
	}
	tree, err := readSHA(out, &commit, func() string { return commit.Tree.SHA }, "tree of commit "+tip+" of "+repo)
	if err != nil {
		return "", "", err
	}
	return tip, tree, nil
}

// moveRef points branch at commit: a new ref when create, else a fast-forward update.
func (c *Client) moveRef(ctx context.Context, repo, branch, commit string, create bool) error {
	var err error
	if create {
		_, err = c.send(ctx, "POST", "repos/"+repo+"/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": commit})
	} else {
		_, err = c.send(ctx, "PATCH", "repos/"+repo+"/git/refs/heads/"+branch, map[string]any{"sha": commit, "force": false})
	}
	if err != nil {
		return fmt.Errorf("forge: move %s of %s to %s: %w", branch, repo, commit, err)
	}
	return nil
}

// post sends body as JSON to a git data endpoint and answers the sha of what it made.
func (c *Client) post(ctx context.Context, path string, body any) (string, error) {
	out, err := c.send(ctx, "POST", path, body)
	if err != nil {
		return "", err
	}
	var res shaJSON
	return readSHA(out, &res, func() string { return res.SHA }, "POST "+path)
}

// readSHA decodes out into v and answers the sha get reads from it; an undecodable answer or a bad sha is
// forge.ErrUnreadable naming what.
func readSHA(out []byte, v any, get func() string, what string) (string, error) {
	if err := decodeStrict(out, v); err != nil {
		return "", fmt.Errorf("%w: %s: %w", forge.ErrUnreadable, what, err)
	}
	if sha := get(); shaPattern.MatchString(sha) {
		return sha, nil
	}
	return "", fmt.Errorf("%w: %s: sha %q", forge.ErrUnreadable, what, get())
}

// send calls gh api with method and body as JSON on stdin.
func (c *Client) send(ctx context.Context, method, path string, body any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("forge: encode %s %s: %w", method, path, err)
	}
	return c.ghWrite(ctx, b, "api", "--method", method, path, "--input", "-")
}
