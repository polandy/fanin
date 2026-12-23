package review

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

const (
	// CommitOrderHeader heads the commit list and the test-first verdict of the evidence (SCENARIOS OC-60).
	CommitOrderHeader = "Commits, oldest first (computed by fanind, verified)"
	// commitMark starts each commit in the git log output.
	commitMark = "\x1e"
	// maxCommits and maxCommitFiles bound what the prompt lists; the verdict is computed over all of them.
	maxCommits     = 100
	maxCommitFiles = 30
)

// Test-first verdicts of orderVerdict.
const (
	orderOK       = "test first"
	orderBroken   = "broken"
	orderNotApply = "not applicable"
)

// commit is one first-parent commit of the PR and the files it changes.
type commit struct {
	sha   string
	files []string
	// helpers are the files of test-only helper packages.
	helpers map[string]bool
	// comments are the source files changed in comments only.
	comments map[string]bool
}

// kind classes file f of the commit: its path, corrected by what a look at the content found.
func (c commit) kind(f string) fileKind {
	switch {
	case c.helpers[f]:
		return kindTest
	case c.comments[f]:
		return kindOther
	}
	return kindOf(f)
}

// orderVerdict is the test-first order of commits, oldest first: the first commit touching source against the first
// touching tests. Docs and other files count as neither. The reason names the commits.
func orderVerdict(commits []commit) (verdict, reason string) {
	firstTest, firstSource := -1, -1
	for i, c := range commits {
		for _, f := range c.files {
			switch c.kind(f) {
			case kindTest:
				if firstTest < 0 {
					firstTest = i
				}
			case kindSource:
				if firstSource < 0 {
					firstSource = i
				}
			}
		}
	}
	switch {
	case firstSource < 0:
		return orderNotApply, "no commit changes source files"
	case firstTest < 0:
		return orderBroken, fmt.Sprintf("source first changes in %s and no commit changes test files", short(commits[firstSource].sha))
	case firstTest < firstSource:
		return orderOK, fmt.Sprintf("tests first change in %s, source in %s, which comes later",
			short(commits[firstTest].sha), short(commits[firstSource].sha))
	case firstTest == firstSource:
		return orderBroken, fmt.Sprintf("tests and source first change together in %s; the failing test is no commit of its own",
			short(commits[firstSource].sha))
	default:
		return orderBroken, fmt.Sprintf("source first changes in %s, tests only later in %s",
			short(commits[firstSource].sha), short(commits[firstTest].sha))
	}
}

type fileKind int

const (
	kindOther fileKind = iota
	kindTest
	kindSource
)

// kindOf classes a repo path: test files (also shell test scripts and fixtures), docs and other non-code files, or
// source.
func kindOf(p string) fileKind {
	base := path.Base(p)
	segs := strings.Split(p, "/")
	for _, s := range segs[:len(segs)-1] {
		switch s {
		case "testdata", "tests", "test", "__tests__", "e2e", "fixtures":
			return kindTest
		case "docs", "vendor":
			return kindOther
		}
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	switch {
	case strings.HasSuffix(base, "_test.go"), strings.Contains(base, ".test."), strings.Contains(base, ".spec."),
		strings.HasPrefix(base, "test_"), strings.HasPrefix(base, "test-"), strings.HasSuffix(stem, "_test"),
		strings.HasSuffix(stem, "-test"), strings.HasSuffix(base, ".bats"):
		return kindTest
	case strings.HasSuffix(base, ".md"), strings.HasSuffix(base, ".txt"), strings.HasSuffix(base, ".lock"),
		strings.HasSuffix(base, ".sum"), base == "LICENSE":
		return kindOther
	}
	return kindSource
}

func short(sha string) string { return sha[:min(len(sha), shortSHA)] }

// parseCommits reads `git log --reverse --first-parent --diff-merges=off --name-only --format=%x1e%H` output.
func parseCommits(out string) []commit {
	var cs []commit
	for _, chunk := range strings.Split(out, commitMark) {
		ls := strings.Split(strings.TrimSpace(chunk), "\n")
		if len(ls) == 0 || strings.TrimSpace(ls[0]) == "" {
			continue
		}
		c := commit{sha: strings.TrimSpace(ls[0])}
		for _, f := range ls[1:] {
			if f = strings.TrimSpace(f); f != "" {
				c.files = append(c.files, f)
			}
		}
		cs = append(cs, c)
	}
	return cs
}

// testFirst computes the test-first fact of the PR head from its first-parent commits above the base; a history that
// cannot be read is an error, never a verdict.
func (r *Reviewer) testFirst(ctx context.Context, req Request, pr forge.PR) ([]commit, model.Fact, error) {
	if pr.BaseBranch == "" || strings.HasPrefix(pr.BaseBranch, "-") {
		return nil, model.Fact{}, fmt.Errorf("%w: %s#%d base branch %q; re-read the PR", ErrUnreadable, req.Repo,
			req.Number, pr.BaseBranch)
	}
	out, err := r.gitOut(ctx, req.Dir, "log", "--reverse", "--first-parent", "--diff-merges=off",
		"--name-only", "--format="+commitMark+"%H", remote+"/"+pr.BaseBranch+".."+pr.HeadSHA)
	if err != nil {
		return nil, model.Fact{}, fmt.Errorf("review: the commits of %s#%d for the test-first order: %w", req.Repo,
			req.Number, err)
	}
	commits := parseCommits(out)
	if len(commits) == 0 {
		return nil, model.Fact{}, fmt.Errorf("%w: git log of %s#%d head %s lists no commit above %s/%s; fetch the base "+
			"again", ErrUnreadable, req.Repo, req.Number, pr.HeadSHA, remote, pr.BaseBranch)
	}
	if commits, err = r.helperVerdict(ctx, req, pr.HeadSHA, commits); err != nil {
		return nil, model.Fact{}, err
	}
	if commits, err = r.commentVerdict(ctx, req.Dir, commits); err != nil {
		return nil, model.Fact{}, err
	}
	verdict, reason := orderVerdict(commits)
	return commits, model.Fact{Name: model.FactTestFirst, Pass: verdict != orderBroken, Reason: reason}, nil
}

// writeCommitOrder lists the PR's first-parent commits oldest first with their files and states the test-first
// verdict as a fact, which it returns.
func (r *Reviewer) writeCommitOrder(ctx context.Context, b *strings.Builder, req Request, pr forge.PR) (model.Fact,
	error) {
	commits, fact, err := r.testFirst(ctx, req, pr)
	if err != nil {
		return model.Fact{}, err
	}
	verdict, reason := orderVerdict(commits)
	fmt.Fprintf(b, "\n## %s\n\nFirst-parent commits of the PR "+
		"(git log --reverse --first-parent --diff-merges=off), oldest first; a merge "+
		"commit from the base lists no files:\n", CommitOrderHeader)
	for i, c := range commits {
		if i == maxCommits {
			fmt.Fprintf(b, "(%d more commits not shown)\n", len(commits)-maxCommits)
			break
		}
		files := c.files
		more := 0
		if len(files) > maxCommitFiles {
			files, more = files[:maxCommitFiles], len(files)-maxCommitFiles
		}
		fmt.Fprintf(b, "%d. %s: %s", i+1, c.sha, strings.Join(files, ", "))
		if more > 0 {
			fmt.Fprintf(b, " (+%d more files)", more)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(b, "\nTest-first order: %s (%s).\nFanind computed this from the commit parents and the test and source paths; "+
		"it is a fact. Never judge the order from the listing yourself and never report it as a blocker when it is %q.",
		verdict, reason, orderOK)
	if verdict == orderBroken {
		b.WriteString(" It is broken: report it as a must-fix blocker unless an owner decision below waives it.")
	}
	b.WriteString("\n")
	return fact, nil
}

// Facts recomputes the facts a review states on the PR's current head, without a review run, and returns that head
// (SCENARIOS OC-63). A PR that is not open or a history that cannot be read is an error, never a verdict.
func (r *Reviewer) Facts(ctx context.Context, req Request) (string, []model.Fact, error) {
	pr, err := readHead(ctx, r.forge, req.Repo, req.Number)
	if err != nil {
		return "", nil, err
	}
	if err := r.git(ctx, req.Dir, nil, "fetch", "-q", remote, pr.HeadBranch); err != nil {
		return "", nil, err
	}
	_, fact, err := r.testFirst(ctx, req, pr)
	if err != nil {
		return "", nil, err
	}
	return pr.HeadSHA, []model.Fact{fact}, nil
}
