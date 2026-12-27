package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	refHead  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	refOld   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	refBase  = "cccccccccccccccccccccccccccccccccccccccc"
	refRepo  = "a/b"
	refURL   = "forge:a/b"
	refState = "/state/purity"

	refOffline = "fatal: offline"
	refRemote  = "remote"
	refGetURL  = "get-url"
)

// refPRs answers the PRs a push names and records what it was asked for.
type refPRs struct {
	prs   map[int]forge.PR
	err   error
	asked []string
	// during runs inside each read; nil does nothing.
	during func()
}

func (f *refPRs) PushPR(_ context.Context, _ config.Project, remote string, pr int) (forge.PR, error) {
	f.asked = append(f.asked, remote)
	if f.during != nil {
		f.during()
	}
	return f.prs[pr], f.err
}

// repoPR is an open PR of the project's own repository at head.
func repoPR(head string) forge.PR {
	return forge.PR{Repo: refRepo, HeadRepo: refRepo, State: forge.StateOpen, HeadBranch: featBranch, HeadSHA: head}
}

func ownArgv(p config.Project, args ...string) []string {
	return append([]string{gitBin, "--git-dir=" + refState + "/" + p.Name + ".git", "-c", "core.attributesFile=/dev/null"}, args...)
}

func refInitArgv(p config.Project) []string {
	return ownArgv(p, "init", "--quiet", "--bare", "--template=", refState+"/"+p.Name+".git")
}

func refOriginArgv(p config.Project) []string {
	return []string{gitBin, "-C", p.Path, refRemote, refGetURL, rhOrigin}
}

// expectOwnRepo scripts the read of origin and the init of the bare repo.
func expectOwnRepo(r *testutil.RecordingRunner, p config.Project) {
	expectOrigin(r, p)
	r.Expect(refInitArgv(p), testutil.Reply{})
}

func expectOrigin(r *testutil.RecordingRunner, p config.Project) {
	r.Expect(refOriginArgv(p), testutil.Reply{Stdout: refURL + "\n"})
}

func refPushArgv(p config.Project, ref forge.OwnRef, commit, expect string) []string {
	return ownArgv(p, "push", "--quiet", "--no-verify", "--force-with-lease=refs/heads/"+string(ref)+":"+expect, "--", refURL,
		commit+":refs/heads/"+string(ref))
}

// see SCENARIOS MG-57
func TestPushRef(t *testing.T) {
	p := testConfig().Projects[0]
	full := RefPush{Ref: forge.RefFull, Commit: refHead, Expect: refOld, Heads: []PRHead{{Number: 7, Head: refHead}}}
	fetch := ownArgv(p, "fetch", "--quiet", "--no-tags", "--", refURL, "+"+refHead+":"+ownCommitRef)
	push := func(r *testutil.RecordingRunner, prs *refPRs, req RefPush) error {
		return GitBranchWork{Runner: r, Own: &OwnRepos{Runner: r, Dir: refState, PRs: prs}}.PushRef(t.Context(), p, req)
	}

	for name, expect := range map[string]string{"replaces_the_expected_commit": refOld, "creates_the_ref": ""} {
		t.Run("MG-57_the_head_of_one_pr_"+name, func(t *testing.T) {
			r, prs := testutil.NewRecordingRunner(t), &refPRs{prs: map[int]forge.PR{7: repoPR(refHead)}}
			expectOwnRepo(r, p)
			r.Expect(fetch, testutil.Reply{})
			r.Expect(refPushArgv(p, forge.RefFull, refHead, expect), testutil.Reply{})
			req := full
			req.Expect = expect
			if err := push(r, prs, req); err != nil {
				t.Errorf("PushRef = %v", err)
			}
			if len(prs.asked) != 1 || prs.asked[0] != refURL {
				t.Errorf("asked for the PRs of %q, want the remote it pushes to", prs.asked)
			}
			r.Done()
		})
	}

	t.Run("MG-57_a_train_tip_is_pushed_from_the_own_repo_when_every_member_is_the_repo's", func(t *testing.T) {
		r, prs := testutil.NewRecordingRunner(t), &refPRs{prs: map[int]forge.PR{7: repoPR(refHead), 8: repoPR(refOld)}}
		expectOwnRepo(r, p)
		r.Expect(refPushArgv(p, forge.RefTrain, refBase, ""), testutil.Reply{})
		if err := push(r, prs, RefPush{Ref: forge.RefTrain, Commit: refBase, Heads: []PRHead{{7, refHead}, {8, refOld}}}); err != nil {
			t.Errorf("PushRef = %v", err)
		}
		r.Done()
	})

	t.Run("MG-57_the_own_repo_is_free_while_the_forge_answers", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		own := &OwnRepos{Runner: r, Dir: refState}
		free := false
		own.PRs = &refPRs{prs: map[int]forge.PR{7: repoPR(refHead)}, during: func() {
			if free = own.mu.TryLock(); free {
				own.mu.Unlock()
			}
		}}
		expectOwnRepo(r, p)
		r.Expect(fetch, testutil.Reply{})
		r.Expect(refPushArgv(p, forge.RefFull, refHead, refOld), testutil.Reply{})
		if err := (GitBranchWork{Runner: r, Own: own}).PushRef(t.Context(), p, full); err != nil || !free {
			t.Errorf("PushRef = %v with the own repo free during the read %v, want it free", err, free)
		}
		r.Done()
	})

	with := func(change func(*RefPush)) RefPush { req := full; change(&req); return req }
	for name, req := range map[string]RefPush{
		"a_person's_branch":             with(func(q *RefPush) { q.Ref = featBranch }),
		"the_base":                      with(func(q *RefPush) { q.Ref = forge.OwnRef(p.Base) }),
		"another_ref_under_fanin":       with(func(q *RefPush) { q.Ref = "fanin/other" }),
		"a_short_commit":                with(func(q *RefPush) { q.Commit = refHead[:7] }),
		"a_branch_name_as_the_lease":    with(func(q *RefPush) { q.Expect = baseMain }),
		"no_pr":                         with(func(q *RefPush) { q.Heads = nil }),
		"two_prs_on_the_full_ref":       with(func(q *RefPush) { q.Heads = []PRHead{{7, refHead}, {8, refHead}} }),
		"a_commit_that_is_not_the_pr's": with(func(q *RefPush) { q.Commit = refBase }),
		"a_pr_without_a_number":         with(func(q *RefPush) { q.Heads = []PRHead{{0, refHead}} }),
		"a_member_without_a_head":       {Ref: forge.RefTrain, Commit: refBase, Heads: []PRHead{{7, ""}}},
	} {
		t.Run("MG-57_"+name+"_is_refused_before_any_call", func(t *testing.T) {
			prs := &refPRs{}
			if err := push(testutil.NewRecordingRunner(t), prs, req); !errors.Is(err, forge.ErrInvalidRequest) || len(prs.asked) != 0 {
				t.Errorf("PushRef = %v after %d forge calls, want %v before any", err, len(prs.asked), forge.ErrInvalidRequest)
			}
		})
	}

	changed := func(change func(*forge.PR)) forge.PR { pr := repoPR(refHead); change(&pr); return pr }
	for name, tc := range map[string]struct {
		pr   forge.PR
		err  error
		want error
	}{
		"a_fork's_head":             {pr: changed(func(pr *forge.PR) { pr.HeadRepo = "worker/b" }), want: forge.ErrForkHead},
		"a_head_of_unknown_origin":  {pr: changed(func(pr *forge.PR) { pr.HeadRepo = "" }), want: forge.ErrForkHead},
		"a_closed_pr":               {pr: changed(func(pr *forge.PR) { pr.State = forge.StateClosed }), want: forge.ErrNotOpen},
		"a_moved_head":              {pr: repoPR(refOld), want: forge.ErrHeadMoved},
		"a_pr_from_the_ref_itself":  {pr: changed(func(pr *forge.PR) { pr.HeadBranch = "fanin/full" }), want: forge.ErrInvalidRequest},
		"an_unreadable_pr":          {pr: repoPR(refHead), err: forge.ErrUnreadable, want: forge.ErrUnreadable},
		"a_forge_without_the_means": {err: forge.ErrNoPushedRefs, want: forge.ErrNoPushedRefs},
	} {
		t.Run("MG-57_"+name+"_pushes_nothing", func(t *testing.T) {
			r, prs := testutil.NewRecordingRunner(t), &refPRs{prs: map[int]forge.PR{7: tc.pr}, err: tc.err}
			expectOrigin(r, p)
			if err := push(r, prs, full); !errors.Is(err, tc.want) || len(prs.asked) != 1 {
				t.Errorf("PushRef = %v after %d forge calls, want %v after one", err, len(prs.asked), tc.want)
			}
			r.Done()
		})
	}
	t.Run("MG-57_one_fork_among_the_members_stops_the_train", func(t *testing.T) {
		fork := repoPR(refOld)
		fork.HeadRepo = "worker/b"
		r, prs := testutil.NewRecordingRunner(t), &refPRs{prs: map[int]forge.PR{7: repoPR(refHead), 8: fork}}
		expectOrigin(r, p)
		err := push(r, prs, RefPush{Ref: forge.RefTrain, Commit: refBase, Heads: []PRHead{{7, refHead}, {8, refOld}}})
		if !errors.Is(err, forge.ErrForkHead) || len(prs.asked) != 2 {
			t.Errorf("PushRef = %v after %d forge calls, want %v after two", err, len(prs.asked), forge.ErrForkHead)
		}
		r.Done()
	})

	broken := testutil.Reply{ExitCode: 128, Stderr: refOffline}
	for name, tc := range map[string]struct {
		script   func(r *testutil.RecordingRunner)
		rejected bool
	}{
		"another_commit_on_the_ref": {rejected: true, script: func(r *testutil.RecordingRunner) {
			expectOwnRepo(r, p)
			r.Expect(fetch, testutil.Reply{})
			r.Expect(refPushArgv(p, forge.RefFull, refHead, refOld), testutil.Reply{ExitCode: 1,
				Stderr: " ! [rejected]        " + refHead + " -> fanin/full (stale info)"})
		}},
		"a_failed_push": {script: func(r *testutil.RecordingRunner) {
			expectOwnRepo(r, p)
			r.Expect(fetch, testutil.Reply{})
			r.Expect(refPushArgv(p, forge.RefFull, refHead, refOld), broken)
		}},
		"a_failed_fetch": {script: func(r *testutil.RecordingRunner) {
			expectOwnRepo(r, p)
			r.Expect(fetch, broken)
		}},
		"a_failed_init": {script: func(r *testutil.RecordingRunner) {
			expectOrigin(r, p)
			r.Expect(refInitArgv(p), broken)
		}},
		"an_unreadable_origin": {script: func(r *testutil.RecordingRunner) {
			r.Expect(refOriginArgv(p), broken)
		}},
	} {
		t.Run("MG-57_"+name+"_is_an_error", func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			tc.script(r)
			err := push(r, &refPRs{prs: map[int]forge.PR{7: repoPR(refHead)}}, full)
			if err == nil || errors.Is(err, ErrPushRejected) != tc.rejected {
				t.Errorf("PushRef = %v, want an error that is a rejected push %v", err, tc.rejected)
			}
			r.Done()
		})
	}
	for name, own := range map[string]*OwnRepos{"no_own_repo": nil, "no_dir": {PRs: &refPRs{}}, "no_forge": {Dir: refState}} {
		t.Run("MG-57_"+name+"_of_its_own_pushes_nothing", func(t *testing.T) {
			if err := (GitBranchWork{Runner: testutil.NewRecordingRunner(t), Own: own}).PushRef(t.Context(), p, full); !errors.Is(err, errNoOwnRepo) {
				t.Errorf("PushRef = %v, want %v", err, errNoOwnRepo)
			}
		})
	}
}

// see SCENARIOS MG-58
func TestPredictTree(t *testing.T) {
	p := testConfig().Projects[0]
	fetch := ownArgv(p, "fetch", "--quiet", "--no-tags", "--", refURL, "+"+refBase+":"+ownBaseRef, "+"+refHead+":"+ownCommitRef)
	merge := ownArgv(p, askMergeTree, "--write-tree", refBase, refHead)
	for name, tc := range map[string]struct {
		fetch, merge testutil.Reply
		tree         string
		conflict     bool
	}{
		"a_clean_merge_gives_its_tree":     {merge: testutil.Reply{Stdout: freshTree + "\n"}, tree: freshTree},
		"a_conflict_is_its_own_answer":     {merge: testutil.Reply{ExitCode: 1, Stdout: freshTree + "\nCONFLICT"}, conflict: true},
		"a_failed_merge-tree_is_an_error":  {merge: testutil.Reply{ExitCode: 128, Stderr: "fatal: bad object"}},
		"an_unreadable_answer_is_an_error": {merge: testutil.Reply{Stdout: "no tree\n"}},
		"a_failed_fetch_is_an_error":       {fetch: testutil.Reply{ExitCode: 128, Stderr: refOffline}},
	} {
		t.Run("MG-58_"+name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			expectOwnRepo(r, p)
			r.Expect(fetch, tc.fetch)
			if tc.fetch.ExitCode == 0 {
				r.Expect(merge, tc.merge)
			}
			got, err := GitBranchWork{Runner: r, Own: &OwnRepos{Runner: r, Dir: refState}}.PredictTree(t.Context(), p, refBase, refHead)
			if got != tc.tree || (err == nil) != (tc.tree != "") || errors.Is(err, ErrMergeConflicts) != tc.conflict {
				t.Errorf("PredictTree = %q, %v; want %q, conflict %v", got, err, tc.tree, tc.conflict)
			}
			r.Done()
		})
	}
	t.Run("MG-58_a_name_that_is_no_commit_id_is_refused_before_git", func(t *testing.T) {
		own := &OwnRepos{Runner: testutil.NewRecordingRunner(t), Dir: refState}
		for _, pair := range [][2]string{{baseMain, refHead}, {refBase, "--stdin"}, {refBase, strings.ToUpper(refHead)}} {
			got, err := GitBranchWork{Runner: testutil.NewRecordingRunner(t), Own: own}.PredictTree(t.Context(), p, pair[0], pair[1])
			if got != "" || !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("PredictTree(%v) = %q, %v; want %v", pair, got, err, forge.ErrInvalidRequest)
			}
		}
	})
	t.Run("MG-58_without_a_repo_of_its_own_there_is_no_tree", func(t *testing.T) {
		if got, err := (GitBranchWork{}).PredictTree(t.Context(), p, refBase, refHead); got != "" || !errors.Is(err, errNoOwnRepo) {
			t.Errorf("PredictTree = %q, %v; want %v", got, err, errNoOwnRepo)
		}
	})
}
