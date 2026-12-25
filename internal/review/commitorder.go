package review

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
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
	// orderExempt is a broken order whose Test-First trailer fanind proved (SCENARIOS OC-74).
	orderExempt = "exempt"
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
	firstTest, firstSource := firstOf(commits, kindTest), firstOf(commits, kindSource)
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

// firstOf is the index of the first commit that changes a file of kind k, -1 for none.
func firstOf(commits []commit, k fileKind) int {
	return slices.IndexFunc(commits, func(c commit) bool {
		return slices.ContainsFunc(c.files, func(f string) bool { return c.kind(f) == k })
	})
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

// order is the test-first order of a PR head: its commits, the verdict and its reason.
type order struct {
	commits         []commit
	verdict, reason string
}

// fact is the test-first fact of the order.
func (o order) fact() model.Fact {
	return model.Fact{Name: model.FactTestFirst, Pass: o.verdict != orderBroken, Reason: o.reason}
}

// testFirst computes the test-first order of the PR head from its first-parent commits above the base and, when it is
// broken, the proof of a Test-First trailer (SCENARIOS OC-74); a history that cannot be read is an error, never a
// verdict.
func (r *Reviewer) testFirst(ctx context.Context, req Request, pr forge.PR) (order, error) {
	if pr.BaseBranch == "" || strings.HasPrefix(pr.BaseBranch, "-") {
		return order{}, fmt.Errorf("%w: %s#%d base branch %q; re-read the PR", ErrUnreadable, req.Repo,
			req.Number, pr.BaseBranch)
	}
	o, err := r.orderFact(ctx, req, pr.BaseBranch, pr.HeadSHA)
	if err != nil {
		return order{}, err
	}
	if len(o.commits) == 0 {
		return order{}, fmt.Errorf("%w: git log of %s#%d head %s lists no commit above %s/%s; fetch the base "+
			"again", ErrUnreadable, req.Repo, req.Number, pr.HeadSHA, remote, pr.BaseBranch)
	}
	return o, nil
}

// orderFact is the test-first order of head's commits above the base, with the proof of a Test-First trailer when it
// is broken (SCENARIOS OC-74); none is "not applicable".
func (r *Reviewer) orderFact(ctx context.Context, req Request, base, head string) (order, error) {
	commits, err := r.orderCommits(ctx, req, base, head)
	if err != nil {
		return order{}, err
	}
	o := order{commits: commits}
	if o.verdict, o.reason = orderVerdict(commits); o.verdict != orderBroken {
		return o, nil
	}
	verdict, note, err := r.exemption(ctx, req.Dir, base, head)
	if err != nil {
		return order{}, err
	}
	if note != "" {
		o.verdict, o.reason = verdict, o.reason+"; "+note
	}
	return o, nil
}

// TestFirst computes the test-first fact of head above origin/base in the worktree dir, as a review of that head
// would; a history that cannot be read is an error, never a verdict (SCENARIOS VF-63).
func TestFirst(ctx context.Context, runner runtime.Runner, dir, base, head string) (model.Fact, error) {
	if base == "" || strings.HasPrefix(base, "-") {
		return model.Fact{}, fmt.Errorf("%w: base branch %q; set the project's base", ErrUnreadable, base)
	}
	o, err := (&Reviewer{runner: runner}).orderFact(ctx, Request{Dir: dir}, base, head)
	if err != nil {
		return model.Fact{}, err
	}
	return o.fact(), nil
}

// orderCommits reads the first-parent commits of head above the base, oldest first, with their files classed for
// orderVerdict; none is no error.
func (r *Reviewer) orderCommits(ctx context.Context, req Request, base, head string) ([]commit, error) {
	out, err := r.gitOut(ctx, req.Dir, "log", "--reverse", "--first-parent", "--diff-merges=off",
		"--name-only", "--format="+commitMark+"%H", remote+"/"+base+".."+head)
	if err != nil {
		return nil, fmt.Errorf("review: the commits of %s for the test-first order: %w", short(head), err)
	}
	commits, err := r.helperVerdict(ctx, req, head, parseCommits(out))
	if err != nil {
		return nil, err
	}
	return r.commentVerdict(ctx, req.Dir, commits)
}

// BrokenOrder is a test-first order that is broken: the first commit that changes source, and its files.
type BrokenOrder struct {
	Commit string
	Files  []string
}

// FileList is the files of the commit on one line, cut like the prompt's list.
func (b BrokenOrder) FileList() string { return fileList(b.Files) }

// PushOrder computes the test-first order of req.Head above base in req.Dir as a review of that head would, less the
// exemptions of withoutExempt, before any PR exists (SCENARIOS GD-13); nil is an order that is not broken or a change of skipPaths only, which gets no
// review.
func PushOrder(ctx context.Context, runner runtime.Runner, req Request, base string, skipPaths []string) (*BrokenOrder,
	error) {
	if err := validateSkip(req.Project, skipPaths); err != nil {
		return nil, err
	}
	r := &Reviewer{runner: runner}
	commits, err := r.orderCommits(ctx, req, base, req.Head)
	if err != nil {
		return nil, err
	}
	if verdict, _ := orderVerdict(commits); verdict != orderBroken {
		return nil, nil
	}
	commits, err = r.withoutExempt(ctx, req, base, commits)
	if err != nil {
		return nil, err
	}
	if verdict, _ := orderVerdict(commits); verdict != orderBroken {
		return nil, nil
	}
	if len(skipPaths) > 0 {
		out, err := r.gitOut(ctx, req.Dir, "diff", "--name-only", "-z", remote+"/"+base+"..."+req.Head)
		if err != nil {
			return nil, fmt.Errorf("review: the changed files of %s for review_skip_paths: %w", short(req.Head), err)
		}
		if LowRisk(skipPaths, strings.FieldsFunc(out, func(c rune) bool { return c == 0 })) {
			return nil, nil
		}
	}
	c := commits[firstOf(commits, kindSource)]
	return &BrokenOrder{Commit: short(c.sha), Files: c.files}, nil
}

// Exemptions of the push order (SCENARIOS GD-16), as in docs/dev/guidelines.md.
const (
	exemptDeps = "chore(deps)"
	exemptCI   = "ci"
	fieldSep   = "\x1f"
)

// testFirstNone matches the waiver line of a commit message, as scripts/check-test-first.sh does.
var testFirstNone = regexp.MustCompile(`(?m)^Test-First: none \([^)]+\)[ \t\r]*$`)

// withoutExempt drops the commits the guidelines exempt from test-first: dependency bumps and CI commits without Go
// files; nil is the result for a branch with a `Test-First: none (<reason>)` line in a message, exempt as a whole.
func (r *Reviewer) withoutExempt(ctx context.Context, req Request, base string, commits []commit) ([]commit, error) {
	out, err := r.gitOut(ctx, req.Dir, "log", "--reverse", "--first-parent", "--no-merges",
		"--format="+commitMark+"%H"+fieldSep+"%s"+fieldSep+"%b",
		remote+"/"+base+".."+req.Head)
	if err != nil {
		return nil, fmt.Errorf("review: the commit messages of %s for the push order: %w", short(req.Head), err)
	}
	subjects := map[string]string{}
	for _, chunk := range strings.Split(out, commitMark) {
		f := strings.SplitN(chunk, fieldSep, 3)
		if len(f) < 3 {
			continue
		}
		if testFirstNone.MatchString(f[2]) {
			return nil, nil
		}
		subjects[strings.TrimSpace(f[0])] = f[1]
	}
	var kept []commit
	for _, c := range commits {
		s := subjects[c.sha]
		if strings.HasPrefix(s, exemptDeps) || (isCISubject(s) && !hasGo(c.files)) {
			continue
		}
		kept = append(kept, c)
	}
	return kept, nil
}

// isCISubject reports whether a commit subject has the type ci.
func isCISubject(s string) bool {
	return s == exemptCI || strings.HasPrefix(s, exemptCI+":") || strings.HasPrefix(s, exemptCI+"(")
}

// hasGo reports whether one of files is a Go file.
func hasGo(files []string) bool {
	return slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, ".go") })
}

// fileList joins files, at most maxCommitFiles of them, and counts the rest.
func fileList(files []string) string {
	if more := len(files) - maxCommitFiles; more > 0 {
		return fmt.Sprintf("%s (+%d more files)", strings.Join(files[:maxCommitFiles], ", "), more)
	}
	return strings.Join(files, ", ")
}

// writeCommitOrder lists the PR's first-parent commits oldest first with their files and states the test-first
// verdict as a fact, which it returns.
func (r *Reviewer) writeCommitOrder(ctx context.Context, b *strings.Builder, req Request, pr forge.PR) (model.Fact,
	error) {
	o, err := r.testFirst(ctx, req, pr)
	if err != nil {
		return model.Fact{}, err
	}
	commits, verdict, reason := o.commits, o.verdict, o.reason
	fmt.Fprintf(b, "\n## %s\n\nFirst-parent commits of the PR "+
		"(git log --reverse --first-parent --diff-merges=off), oldest first; a merge "+
		"commit from the base lists no files:\n", CommitOrderHeader)
	for i, c := range commits {
		if i == maxCommits {
			fmt.Fprintf(b, "(%d more commits not shown)\n", len(commits)-maxCommits)
			break
		}
		fmt.Fprintf(b, "%d. %s: %s\n", i+1, c.sha, fileList(c.files))
	}
	fmt.Fprintf(b, "\nTest-first order: %s (%s).\nFanind computed this from the commit parents and the test and source paths; "+
		"it is a fact. Never judge the order from the listing yourself and never report it as a blocker when it is %q.",
		verdict, reason, orderOK)
	if verdict == orderExempt {
		b.WriteString(" It is exempt: fanind proved the Test-First trailer from the diff against the merge base; it is " +
			"a fact, do not report the order.")
	}
	if verdict == orderBroken {
		b.WriteString(" It is broken: name it in the comment as a minor finding unless an owner decision below waives it. Whether " +
			"the changed behaviour has an effective test is a question of its own.")
	}
	b.WriteString("\n")
	return o.fact(), nil
}

// Facts recomputes the facts a review states on the PR's current head, without a review run, and returns that head
// (SCENARIOS OC-63). A PR that is not open or a history that cannot be read is an error, never a verdict.
func (r *Reviewer) Facts(ctx context.Context, req Request) (string, []model.Fact, error) {
	pr, err := readHead(ctx, r.forge, req.Repo, req.Number)
	if err != nil {
		return "", nil, err
	}
	if err := r.fetch(ctx, req.Dir, pr); err != nil {
		return "", nil, err
	}
	o, err := r.testFirst(ctx, req, pr)
	if err != nil {
		return "", nil, err
	}
	return pr.HeadSHA, []model.Fact{o.fact()}, nil
}
