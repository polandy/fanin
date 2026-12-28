//go:build integration

package review_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

const (
	ownLine     = "own change after the ready review"
	baseLine    = "change of the base"
	resolveLine = "resolved by hand"
)

// promptRunner is real git with a fake reviewer that keeps its prompt; failing names an argument whose git call fails.
type promptRunner struct {
	exec.Runner
	prompt  string
	failing string
	// forge learns each run's marker, so the run's comment is its own (OC-82).
	forge *fakeForge
}

func (r *promptRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if slices.Equal(cmd.Argv, loginArgv) {
		return runtime.Result{Stdout: []byte(reviewLogin + "\n")}, nil
	}
	if cmd.Argv[0] == claudeBin {
		r.prompt = string(cmd.Stdin)
		r.forge.ran(cmd.Stdin)
		return runtime.Result{Stdout: []byte(okJSON)}, nil
	}
	for _, a := range cmd.Argv {
		if r.failing != "" && a == r.failing {
			return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 128, StderrTail: "fatal: scripted"}
		}
	}
	return r.Runner.Run(ctx, cmd)
}

// readyRepo is a repository whose PR branch adds own lines and was reviewed ready at since.
type readyRepo struct {
	t     *testing.T
	dir   string
	since string
	// mergeBase is the merge base of since with the base that its review recorded.
	mergeBase string
	// ran is the head whose review text is kept, when since is a carried base merge; empty is since.
	ran string
	// kept is that review text; empty is readyBody.
	kept string
}

// numbered is n lines of word and a number.
func numbered(n int, word string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%s %d\n", word, i)
	}
	return b.String()
}

func newReadyRepo(t *testing.T, own int) *readyRepo {
	t.Helper()
	r := &readyRepo{t: t, dir: t.TempDir()}
	repoGit(t, r.dir, "init", "-q", "-b", baseBranch)
	repoGit(t, r.dir, "remote", "add", gitRemote, r.dir)
	r.commit(map[string]string{"shared.txt": "first\nsecond\n", "base.txt": "base\n"})
	r.mergeBase = r.head()
	repoGit(t, r.dir, "checkout", "-q", "-b", headBranch)
	r.commit(map[string]string{"internal/own.go": numbered(own, "own")})
	r.since = r.head()
	return r
}

func (r *readyRepo) commit(content map[string]string) {
	r.t.Helper()
	writeFiles(r.t, r.dir, content)
	repoGit(r.t, r.dir, "add", "-A")
	repoGit(r.t, r.dir, "commit", "-q", "-m", "c")
}

func (r *readyRepo) head() string {
	return strings.TrimSpace(repoGit(r.t, r.dir, "rev-parse", "HEAD"))
}

// subSHA is the commit a gitlink of the PR points to; git never needs the object.
const subSHA = "1234567890123456789012345678901234567890"

// gitlink commits a gitlink sub at subSHA with content and an own line of code.
func (r *readyRepo) gitlink(content map[string]string) {
	r.t.Helper()
	// an empty directory is an unpopulated submodule, which add -A keeps
	if err := os.Mkdir(filepath.Join(r.dir, "sub"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	repoGit(r.t, r.dir, "update-index", "--add", "--cacheinfo", "160000,"+subSHA+",sub")
	r.commit(content)
	r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
}

// onBranch commits content on branch, made from the base if it is new, and comes back to the PR branch.
func (r *readyRepo) onBranch(branch string, content map[string]string) {
	r.t.Helper()
	if branch == baseBranch {
		repoGit(r.t, r.dir, "checkout", "-q", branch)
	} else {
		repoGit(r.t, r.dir, "checkout", "-q", "-b", branch, baseBranch)
	}
	r.commit(content)
	repoGit(r.t, r.dir, "checkout", "-q", headBranch)
}

// merge merges branch into the PR branch; resolve, when set, settles the conflict the merge must stop at by hand.
func (r *readyRepo) merge(branch string, resolve map[string]string) {
	r.t.Helper()
	if resolve == nil {
		repoGit(r.t, r.dir, "merge", "-q", "--no-edit", branch)
		return
	}
	var exit *runtime.ExitError
	if _, err := gitCall(r.dir, "merge", "-q", "--no-edit", branch); !errors.As(err, &exit) || exit.Code != 1 {
		r.t.Fatalf("merge of %s: %v, want a conflict", branch, err)
	}
	r.commit(resolve)
}

func gitCall(dir string, args ...string) (runtime.Result, error) {
	return exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv:    append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@t", "-C", dir}, args...),
		Timeout: runtime.GitTimeout,
	})
}

func repoGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	res, err := gitCall(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return string(res.Stdout)
}

func writeFiles(t *testing.T, dir string, content map[string]string) {
	t.Helper()
	for name, body := range content {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// review runs a real review of the PR head after the ready review of since, with edit applied first.
func (r *readyRepo) review(edit func(*fakeForge, *review.Request, *promptRunner, *review.Config)) (review.Result,
	string) {
	r.t.Helper()
	f := newForge([]forge.Comment{comment(9, readyBody)}, []forge.Comment{comment(9, readyBody), comment(10, readyBody)})
	f.pr.HeadSHA = r.head()
	f.statuses = []forge.Status{{Repo: repo, SHA: r.since, Context: gate.ReviewContext, State: forge.StatusSuccess}}
	req := request()
	req.Dir, req.Head, req.Since = r.dir, f.pr.HeadSHA, r.since
	req.History = []review.PastReview{{Head: r.since, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: r.mergeBase,
		Decisions: review.DecisionsKey("")}}
	run := &promptRunner{forge: f}
	s := newSetup(run, f)
	s.runner = run
	s.texts = keptTexts(r.t, cmp.Or(r.ran, r.since), cmp.Or(r.kept, readyBody))
	if edit != nil {
		edit(f, &req, run, &s.cfg)
	}
	got, err := s.reviewer().Review(r.t.Context(), req)
	if err != nil {
		r.t.Fatalf("Review: %v", err)
	}
	return got, run.prompt
}

// see SCENARIOS OC-86: a real repository's new part since a ready review is the own commits and the hand resolutions.
func TestNewPartRealGitOC86(t *testing.T) {
	for _, tc := range []struct {
		name     string
		build    func(r *readyRepo)
		want     []string
		mustNot  []string
		wantKind model.ReviewKind
	}{
		{"OC-86_one_own_commit_after_ready", func(r *readyRepo) {
			r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		}, []string{"+" + ownLine}, nil, model.ReviewNewPart},
		{"OC-86_a_clean_base_merge_plus_an_own_commit", func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
			r.merge(baseBranch, nil)
			r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		}, []string{"+" + ownLine}, []string{baseLine}, model.ReviewNewPart},
		{"OC-86_a_submodule_bump_hidden_by_the_git_config_is_read", func(r *readyRepo) {
			repoGit(t, r.dir, "config", "diff.ignoreSubmodules", "all")
			r.gitlink(nil)
		}, []string{"+Subproject commit " + subSHA}, nil, model.ReviewNewPart},
		{"OC-86_a_submodule_bump_hidden_by_gitmodules_is_read", func(r *readyRepo) {
			r.gitlink(map[string]string{".gitmodules": "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n"})
		}, []string{"+Subproject commit " + subSHA}, nil, model.ReviewNewPart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReadyRepo(t, 100)
			tc.build(r)
			got, p := r.review(nil)
			if got.Kind != tc.wantKind || got.Since != r.since || got.Fallback != "" {
				t.Fatalf("Result kind %q since %q fallback %q, want %s since %s", got.Kind, got.Since, got.Fallback,
					tc.wantKind, r.since)
			}
			for _, w := range append([]string{review.NewPartHeader}, tc.want...) {
				if !strings.Contains(p, w) {
					t.Errorf("prompt lacks %q:\n%s", w, p)
				}
			}
			for _, w := range tc.mustNot {
				if strings.Contains(p, w) {
					t.Errorf("prompt carries the base's %q:\n%s", w, p)
				}
			}
		})
	}
}

// see SCENARIOS OC-87: a base branch rewritten under the same name after the ready review leaves base commits as PR
// content nobody read, so the whole PR is reviewed.
func TestNewPartRewrittenBaseRealGitOC87(t *testing.T) {
	r := &readyRepo{t: t, dir: t.TempDir()}
	repoGit(t, r.dir, "init", "-q", "-b", baseBranch)
	repoGit(t, r.dir, "remote", "add", gitRemote, r.dir)
	r.commit(map[string]string{"base.txt": "base\n"})
	repoGit(t, r.dir, "checkout", "-q", "-b", otherBase)
	r.commit(map[string]string{"internal/stack.go": numbered(300, "stack")})
	r.mergeBase = r.head()
	repoGit(t, r.dir, "checkout", "-q", "-b", headBranch)
	r.commit(map[string]string{"internal/own.go": numbered(100, "own")})
	r.since = r.head()
	repoGit(t, r.dir, "branch", "-f", otherBase, otherBase+"~1")
	r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
	got, p := r.review(func(f *fakeForge, req *review.Request, _ *promptRunner, _ *review.Config) {
		f.pr.BaseBranch, req.History[0].Base = otherBase, otherBase
	})
	if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackMergeBase {
		t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
			review.FallbackMergeBase)
	}
	if strings.Contains(p, review.NewPartHeader) {
		t.Errorf("prompt is of the new part:\n%s", p)
	}
}

// see SCENARIOS OC-87: a base rewritten after a carried base merge drops commits the carry took as base content, so
// they are PR content nobody read and the whole PR is reviewed.
func TestNewPartBaseRewrittenAfterCarryRealGitOC87(t *testing.T) {
	r := newReadyRepo(t, 100)
	whole, oldBase := r.since, r.mergeBase
	r.onBranch(baseBranch, map[string]string{"internal/base.go": numbered(300, "base")})
	newBase := strings.TrimSpace(repoGit(t, r.dir, "rev-parse", baseBranch))
	r.merge(baseBranch, nil)
	r.since, r.ran = r.head(), whole
	repoGit(t, r.dir, "branch", "-f", baseBranch, oldBase)
	r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
	got, p := r.review(func(_ *fakeForge, req *review.Request, _ *promptRunner, _ *review.Config) {
		ran := req.History[0]
		ran.Head, ran.MergeBase = whole, oldBase
		carried := ran
		carried.Head, carried.Kind, carried.MergeBase, carried.Earlier = r.since, model.ReviewCarried, newBase, whole
		req.History = []review.PastReview{ran, carried}
	})
	if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackMergeBase {
		t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
			review.FallbackMergeBase)
	}
	if strings.Contains(p, review.NewPartHeader) {
		t.Errorf("prompt is of the new part:\n%s", p)
	}
}

// see SCENARIOS OC-87: each fallback reads the whole PR of a real repository.
func TestNewPartFallbackRealGitOC87(t *testing.T) {
	small := func(r *readyRepo) { r.commit(map[string]string{"internal/fix.go": ownLine + "\n"}) }
	for _, tc := range []struct {
		name  string
		own   int
		build func(r *readyRepo)
		edit  func(*fakeForge, *review.Request, *promptRunner, *review.Config)
		want  string
	}{
		{"OC-87_a_rewritten_branch", 100, func(r *readyRepo) {
			writeFiles(t, r.dir, map[string]string{"internal/own.go": "rewritten\n"})
			repoGit(t, r.dir, "commit", "-q", "-a", "--amend", "-m", "c")
		}, nil, review.FallbackRewritten},
		{"OC-87_a_merge_from_a_branch_that_is_not_the_base", 100, func(r *readyRepo) {
			r.onBranch("other", map[string]string{"other.txt": "other\n"})
			r.merge("other", nil)
		}, nil, review.FallbackNotBase},
		{"OC-87_a_workflow_file", 100, func(r *readyRepo) {
			r.commit(map[string]string{".github/workflows/ci.yml": "on: push\n"})
		}, nil, review.FallbackGuarded},
		{"OC-87_a_migration", 100, func(r *readyRepo) {
			r.commit(map[string]string{"internal/store/migrations/0042_x.sql": "select 1;\n"})
		}, nil, review.FallbackGuarded},
		{"OC-87_a_guard_path", 100, small, func(_ *fakeForge, _ *review.Request, _ *promptRunner, cfg *review.Config) {
			cfg.GuardPaths = []string{"internal/fix.go"}
		}, review.FallbackGuarded},
		{"OC-87_an_owner_path", 100, func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{ownersTx: "internal/fix.go\n"})
			r.merge(baseBranch, nil)
			small(r)
		}, func(_ *fakeForge, _ *review.Request, _ *promptRunner, cfg *review.Config) {
			cfg.OwnerPathsFile = ownersTx
		}, review.FallbackGuarded},
		{"OC-87_over_400_changed_lines", 1000, func(r *readyRepo) {
			r.commit(map[string]string{"internal/fix.go": numbered(review.NewPartMaxLines+1, "fix")})
		}, nil, review.FallbackLarge},
		{"OC-87_over_half_of_the_PR", 100, func(r *readyRepo) {
			r.commit(map[string]string{"internal/fix.go": numbered(101, "fix")})
		}, nil, review.FallbackShare},
		{"OC-87_added_decisions", 100, small, func(f *fakeForge, _ *review.Request, _ *promptRunner, _ *review.Config) {
			f.pr.Body = "## Decisions (self)\n\n- took option A\n"
		}, review.FallbackDecisions},
		{"OC-87_the_third_review_in_a_row", 100, small, func(_ *fakeForge, req *review.Request, _ *promptRunner,
			_ *review.Config) {
			whole, mid, part := req.History[0], req.History[0], req.History[0]
			whole.Head, mid.Head, mid.Kind, part.Kind = newSHA, midSHA, model.ReviewNewPart, model.ReviewNewPart
			req.History = []review.PastReview{whole, mid, part}
		}, review.FallbackThird},
		{"OC-87_a_binary_file", 100, func(r *readyRepo) {
			r.commit(map[string]string{"internal/logo.bin": "\x00\x01\x02"})
		}, nil, review.FallbackBinary},
		{"OC-87_a_file_the_base_marks_binary", 100, func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{".gitattributes": "*.dat -diff\n"})
			r.merge(baseBranch, nil)
			r.commit(map[string]string{"internal/x.dat": ownLine + "\n"})
		}, nil, review.FallbackBinary},
		{"OC-87_a_failing_git_call", 100, func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
			r.merge(baseBranch, nil)
			small(r)
		}, func(_ *fakeForge, _ *review.Request, run *promptRunner, _ *review.Config) {
			run.failing = "--all"
		}, review.FallbackGit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReadyRepo(t, tc.own)
			tc.build(r)
			got, p := r.review(tc.edit)
			if got.Kind != model.ReviewWhole || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback, tc.want)
			}
			if strings.Contains(p, review.NewPartHeader) {
				t.Errorf("prompt is of the new part:\n%s", p)
			}
		})
	}
}

// sharedPath is a file of the base that both sides of a later merge may change.
const sharedPath = "internal/shared.go"

// reviewedOnBase adds sharedPath with content on the base and merges it: the head the newest whole review read.
func reviewedOnBase(r *readyRepo, content string) {
	r.t.Helper()
	r.onBranch(baseBranch, map[string]string{sharedPath: content})
	r.merge(baseBranch, nil)
	r.since = r.head()
	r.mergeBase = strings.TrimSpace(repoGit(r.t, r.dir, "rev-parse", baseBranch))
}

// chainEntry is a recorded review of head of kind k from mergeBase.
func chainEntry(head string, k model.ReviewKind, mergeBase, earlier string) review.PastReview {
	return review.PastReview{Head: head, Kind: k, Base: baseBranch, MergeBase: mergeBase, Earlier: earlier,
		Decisions: review.DecisionsKey("")}
}

// see SCENARIOS OC-87: what the new part builds on is proven from the newest whole review to the head, not only since
// the ready head, so PR content that entered between them unread reads the whole PR.
func TestNewPartWholeChainRealGitOC87(t *testing.T) {
	small := func(r *readyRepo) { r.commit(map[string]string{"internal/fix.go": ownLine + "\n"}) }
	for _, tc := range []struct {
		name     string
		build    func(r *readyRepo) []review.PastReview
		wantKind model.ReviewKind
		want     string
	}{
		{"OC-87_a_conflicted_merge_under_a_fix_diff_before_the_ready_head", func(r *readyRepo) []review.PastReview {
			reviewedOnBase(r, "shared\n")
			whole := chainEntry(r.since, model.ReviewWhole, r.mergeBase, "")
			r.commit(map[string]string{sharedPath: "of the PR\n"})
			r.onBranch(baseBranch, map[string]string{sharedPath: "of the base\n"})
			r.merge(baseBranch, map[string]string{sharedPath: resolveLine + "\n"})
			r.since = r.head()
			r.mergeBase = strings.TrimSpace(repoGit(r.t, r.dir, "rev-parse", baseBranch))
			small(r)
			return []review.PastReview{whole, chainEntry(r.since, model.ReviewFixDiff, r.mergeBase, "")}
		}, model.ReviewWhole, review.FallbackConflict},
		{"OC-86_a_carried_clean_base_merge_then_a_few_own_lines", func(r *readyRepo) []review.PastReview {
			whole := chainEntry(r.since, model.ReviewWhole, r.mergeBase, "")
			r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
			r.merge(baseBranch, nil)
			r.since, r.ran = r.head(), whole.Head
			carried := chainEntry(r.since, model.ReviewCarried,
				strings.TrimSpace(repoGit(r.t, r.dir, "rev-parse", baseBranch)), whole.Head)
			r.commit(map[string]string{"internal/fix.go": ownLine + "\nsecond\nthird\n"})
			return []review.PastReview{whole, carried}
		}, model.ReviewNewPart, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReadyRepo(t, 100)
			h := tc.build(r)
			got, p := r.review(func(_ *fakeForge, req *review.Request, _ *promptRunner, _ *review.Config) {
				req.History = h
			})
			if got.Kind != tc.wantKind || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want %s for %q", got.Kind, got.Fallback, tc.wantKind, tc.want)
			}
			if isNew := strings.Contains(p, review.NewPartHeader); isNew != (tc.wantKind == model.ReviewNewPart) {
				t.Errorf("prompt of the new part = %t, want %t:\n%s", isNew, tc.wantKind == model.ReviewNewPart, p)
			}
		})
	}
}

// see SCENARIOS OC-87: a base merge is clean only when no path changed on both sides since its one merge base and
// the merge commit takes each path from the side that changed it; no attribute, driver or setting counts.
func TestNewPartBaseMergeRealGitOC87(t *testing.T) {
	lines := numbered(50, "line")
	top, bottom := "changed\n"+lines[len("line 0\n"):], lines[:len(lines)-len("line 49\n")]+"changed\n"
	// bothChange changes sharedPath on the base to base and on the PR to own, with attrs as the clone's attributes,
	// and merges the base; a conflict is settled with the PR's side.
	bothChange := func(attrs, base, own string) func(r *readyRepo) {
		return func(r *readyRepo) {
			reviewedOnBase(r, lines)
			writeFiles(r.t, r.dir, map[string]string{".git/info/attributes": attrs})
			r.onBranch(baseBranch, map[string]string{sharedPath: base})
			r.commit(map[string]string{sharedPath: own})
			if _, err := gitCall(r.dir, "merge", "-q", "--no-edit", baseBranch); err != nil {
				r.commit(map[string]string{sharedPath: own})
			}
			r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		}
	}
	for _, tc := range []struct {
		name  string
		build func(r *readyRepo)
		kind  model.ReviewKind
		want  string
	}{
		{"OC-86_a_merge_of_disjoint_files_is_read_as_its_new_part", bothChangeNone(lines), model.ReviewNewPart, ""},
		{"OC-87_one_file_changed_at_two_far_apart_places", bothChange("", top, bottom), model.ReviewWhole,
			review.FallbackConflict},
		{"OC-87_a_union_merge", bothChange(sharedPath+" merge=union\n", top, "own\n"+lines), model.ReviewWhole,
			review.FallbackConflict},
		{"OC-87_a_binary_file", bothChange("", "\x00base", "\x00own"), model.ReviewWhole, review.FallbackConflict},
		{"OC-87_a_file_marked_-merge", bothChange(sharedPath+" -merge\n", top, bottom), model.ReviewWhole,
			review.FallbackConflict},
		{"OC-87_a_custom_merge_driver", func(r *readyRepo) {
			repoGit(r.t, r.dir, "config", "merge.keep.driver", "true")
			bothChange(sharedPath+" merge=keep\n", top, "own\n"+lines)(r)
		}, model.ReviewWhole, review.FallbackConflict},
		{"OC-87_a_hand_edit_in_the_merge_of_a_path_one_side_changed", func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
			repoGit(r.t, r.dir, "merge", "-q", "--no-commit", "--no-ff", baseBranch)
			r.commit(map[string]string{"base.txt": resolveLine + "\n"})
			r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		}, model.ReviewWhole, review.FallbackMergeEdit},
		{"OC-87_a_directory_renamed_by_the_PR_with_a_new_base_file_in_it", func(r *readyRepo) {
			reviewedOnBase(r, lines)
			repoGit(r.t, r.dir, "mv", "internal", "lib")
			repoGit(r.t, r.dir, "commit", "-q", "-m", "c")
			r.onBranch(baseBranch, map[string]string{"internal/base.go": baseLine + "\n"})
			if _, err := gitCall(r.dir, "merge", "-q", "--no-edit", baseBranch); err != nil {
				r.commit(nil)
			}
			r.commit(map[string]string{"lib/fix.go": ownLine + "\n"})
		}, model.ReviewWhole, review.FallbackMergeEdit},
		{"OC-87_a_merge_with_two_merge_bases", func(r *readyRepo) {
			r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
			first := strings.TrimSpace(repoGit(r.t, r.dir, "rev-parse", baseBranch))
			repoGit(r.t, r.dir, "checkout", "-q", baseBranch)
			repoGit(r.t, r.dir, "merge", "-q", "--no-edit", headBranch)
			repoGit(r.t, r.dir, "checkout", "-q", headBranch)
			repoGit(r.t, r.dir, "merge", "-q", "--no-edit", first)
			r.onBranch(baseBranch, map[string]string{"base2.txt": baseLine + "\n"})
			r.merge(baseBranch, nil)
			r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
		}, model.ReviewWhole, review.FallbackMergeBases},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReadyRepo(t, 100)
			tc.build(r)
			got, p := r.review(nil)
			if got.Kind != tc.kind || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want %s for %q", got.Kind, got.Fallback, tc.kind, tc.want)
			}
			if isNew := strings.Contains(p, review.NewPartHeader); isNew != (tc.kind == model.ReviewNewPart) {
				t.Errorf("prompt of the new part = %t, want %t:\n%s", isNew, tc.kind == model.ReviewNewPart, p)
			}
		})
	}
}

// bothChangeNone is a base merge of files only one side changed each, after the ready review of sharedPath.
func bothChangeNone(lines string) func(r *readyRepo) {
	return func(r *readyRepo) {
		reviewedOnBase(r, lines)
		r.onBranch(baseBranch, map[string]string{"base.txt": baseLine + "\n"})
		r.commit(map[string]string{sharedPath: "own\n" + lines})
		r.merge(baseBranch, nil)
		r.commit(map[string]string{"internal/fix.go": ownLine + "\n"})
	}
}
