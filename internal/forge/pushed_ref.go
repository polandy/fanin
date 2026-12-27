package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// OwnRef is a branch only fanind pushes, so that a project's CI runs on the commit it names (ADR-0039).
type OwnRef string

// The refs fanind owns; it pushes no other branch as one.
const (
	// RefFull runs the full CI on the head of the PR with the merge turn.
	RefFull OwnRef = "fanin/full"
	// RefTrain runs the full CI on the tip of a merge train.
	RefTrain OwnRef = "fanin/train"
)

var (
	// ErrNoPushedRefs is a forge that has no proven CI on a ref fanind pushes (SCENARIOS MG-53).
	ErrNoPushedRefs = errors.New("forge: CI on a ref fanind pushes is not supported")
	// ErrForkHead is a PR whose head is in a fork, or in a repository the forge does not name.
	ErrForkHead = errors.New("forge: PR head is not in the project's repository")
)

var commitID = regexp.MustCompile(`\A[0-9a-f]{40}([0-9a-f]{24})?\z`)

// IsCommitID reports whether s is a full commit id, not a short one or a name.
func IsCommitID(s string) bool { return commitID.MatchString(s) }

// Check is ErrInvalidRequest unless r is one of fanind's refs and not the project's base branch.
func (r OwnRef) Check(base string) error {
	if r != RefFull && r != RefTrain {
		return fmt.Errorf("%w: push to %q; fanind pushes only %s and %s", ErrInvalidRequest, string(r), RefFull, RefTrain)
	}
	if string(r) == base {
		return fmt.Errorf("%w: %s is the project's base branch; set another base", ErrInvalidRequest, r)
	}
	return nil
}

// gitHubHosts are the hosts of github.com; the second serves ssh on port 443.
var gitHubHosts = []string{"github.com", "ssh.github.com"}

// IsGitHubRemote reports whether a git remote is exactly repo (owner/name) on github.com, over https or ssh; a local
// path, another host and an ssh alias are not (SCENARIOS MG-51).
func IsGitHubRemote(remote, repo string) bool {
	host, path, scp := strings.Cut(remote, ":")
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil || u.Scheme != "https" && u.Scheme != "ssh" || u.RawQuery != "" || u.Fragment != "" {
			return false
		}
		host, path = u.Hostname(), strings.TrimPrefix(u.EscapedPath(), "/")
	} else {
		if !scp || strings.Contains(host, "/") { // a slash before the colon makes it a local path
			return false
		}
		host = host[strings.LastIndex(host, "@")+1:]
	}
	return slices.Contains(gitHubHosts, strings.ToLower(host)) && strings.TrimSuffix(path, ".git") == repo
}

// OwnHead is ErrForkHead unless the head of pr is in pr's own repository; an unreadable origin counts as a fork.
func OwnHead(pr PR) error {
	if pr.Repo == "" || pr.Fork || !strings.EqualFold(pr.HeadRepo, pr.Repo) {
		return fmt.Errorf("%w: %s#%d has its head in %q", ErrForkHead, pr.Repo, pr.Number, pr.HeadRepo)
	}
	return nil
}

// RefCheck is a check of a commit with the branch its run was for.
type RefCheck struct {
	Check
	// Ref is a branch name such as fanin/full; empty for a commit status and a run without a named branch.
	Ref string
}

// PushedRefs reads what CI said about one commit on every ref it ran for (SCENARIOS MG-53). Both take a full commit id.
type PushedRefs interface {
	// RefChecks returns all checks of commit sha, the newest run of each check per ref.
	RefChecks(ctx context.Context, repo, sha string) ([]RefCheck, error)
	// CommitTree returns the tree id of commit sha.
	CommitTree(ctx context.Context, repo, sha string) (string, error)
}

// LatestPerRef is LatestPerCheck within each ref, so a run for one ref never hides a run for another.
func LatestPerRef(checks []RefCheck) []RefCheck {
	var refs []string
	byRef := map[string][]Check{}
	for _, c := range checks {
		if _, seen := byRef[c.Ref]; !seen {
			refs = append(refs, c.Ref)
		}
		byRef[c.Ref] = append(byRef[c.Ref], c.Check)
	}
	out := make([]RefCheck, 0, len(checks))
	for _, ref := range refs {
		for _, c := range LatestPerCheck(byRef[ref]) {
			out = append(out, RefCheck{Check: c, Ref: ref})
		}
	}
	return out
}
