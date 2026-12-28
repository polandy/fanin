package sched

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const treeA1 = "/r/alpha-a1"

// mergeRev is the last merge commit the fake log answers.
const mergeRev = "abcdef1234567"

// baseAnswer is a forge whose base branch holds commit on.
type baseAnswer struct {
	on  string
	err error
}

func (b baseAnswer) OnBase(_ context.Context, _ config.Project, commit string) (bool, error) {
	return b.err == nil && commit == b.on, b.err
}

func TestMergeFacts(t *testing.T) {
	p := testConfig().Projects[0]
	git := func(args ...string) []string { return append([]string{gitBin, "-C", treeA1}, args...) }
	merges := git("rev-list", "--merges", "--max-count=1", "origin/"+p.Base+"..HEAD", "--")
	check := mergecheck.Argv(treeA1, mergecheck.All, mergeRev)

	t.Run("AW-59_a_dropped_file_of_the_last_merge_is_named", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(merges, testutil.Reply{Stdout: mergeRev + "\n"})
		r.Expect(check, testutil.Reply{ExitCode: 1, Stderr: "the merge drops internal/x.go"})
		got, err := GitBranchWork{Runner: r}.MergeFacts(t.Context(), p, treeA1)
		r.Done()
		if err != nil || !strings.Contains(got, "abcdef1") || !strings.Contains(got, "drops internal/x.go") {
			t.Errorf("MergeFacts = %q, %v; want the merge and the dropped file", got, err)
		}
	})

	t.Run("AW-59_a_clean_merge_and_a_branch_without_a_merge_have_no_facts", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(merges, testutil.Reply{Stdout: mergeRev + "\n"})
		r.Expect(check, testutil.Reply{})
		got, err := GitBranchWork{Runner: r}.MergeFacts(t.Context(), p, treeA1)
		if err != nil || got != "" {
			t.Errorf("clean merge: MergeFacts = %q, %v; want none", got, err)
		}
		r = testutil.NewRecordingRunner(t)
		r.Expect(merges, testutil.Reply{})
		got, err = GitBranchWork{Runner: r}.MergeFacts(t.Context(), p, treeA1)
		r.Done()
		if err != nil || got != "" {
			t.Errorf("no merge: MergeFacts = %q, %v; want none", got, err)
		}
	})

	t.Run("AW-59_an_unreadable_log_or_a_check_that_cannot_run_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(merges, testutil.Reply{ExitCode: 128, Stderr: "bad"})
		if _, err := (GitBranchWork{Runner: r}).MergeFacts(t.Context(), p, treeA1); err == nil {
			t.Error("MergeFacts with an unreadable log = nil, want an error")
		}
		r = testutil.NewRecordingRunner(t)
		r.Expect(merges, testutil.Reply{Stdout: mergeRev + "\n"})
		r.Expect(check, testutil.Reply{ExitCode: 2, Stderr: "not a work tree"})
		if _, err := (GitBranchWork{Runner: r}).MergeFacts(t.Context(), p, treeA1); !errors.Is(err, mergecheck.ErrRun) {
			t.Errorf("err = %v, want ErrRun", err)
		}
	})
}

func TestGitBranchWork(t *testing.T) {
	p := testConfig().Projects[0]
	git := func(args ...string) []string { return append([]string{gitBin, "-C", treeA1}, args...) }
	status := git("status", "--porcelain")
	unpushed := git("rev-list", "--count", "HEAD", "--not", "--remotes=origin")

	t.Run("AW-36_uncommitted_work_is_committed_and_pushed_to_the_run_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{Stdout: " M parse.go\n?? parse_test.go\n"})
		r.Expect(git("add", "-A"), testutil.Reply{})
		r.Expect(git("commit", "--no-verify", "-m", "wip: run 1"), testutil.Reply{})
		r.Expect(git("rev-parse", "--short", "HEAD"), testutil.Reply{Stdout: "def5678\n"})
		r.Expect(git("push", "--no-verify", "origin", "HEAD:refs/heads/feat/a1"), testutil.Reply{})
		got, err := GitBranchWork{Runner: r}.Save(t.Context(), p, treeA1, branchA1, "wip: run 1")
		if err != nil || got != wipHash {
			t.Errorf("Save = %q, %v; want def5678", got, err)
		}
	})

	t.Run("AW-36_a_clean_tree_commits_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{})
		r.Expect(unpushed, testutil.Reply{Stdout: "0\n"})
		got, err := GitBranchWork{Runner: r}.Save(t.Context(), p, treeA1, branchA1, "wip: run 1")
		if err != nil || got != "" {
			t.Errorf("Save = %q, %v; want nothing saved", got, err)
		}
	})

	t.Run("AW-51_a_clean_tree_with_unpushed_commits_pushes_them", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{})
		r.Expect(unpushed, testutil.Reply{Stdout: "5\n"})
		r.Expect(git("rev-parse", "HEAD"), testutil.Reply{Stdout: headSecond + "\n"})
		r.Expect(git("push", "--no-verify", "origin", headSecond+":refs/heads/feat/a1"), testutil.Reply{})
		got, err := GitBranchWork{Runner: r}.Save(t.Context(), p, treeA1, branchA1, "wip: run 1")
		if err != nil || got != "" {
			t.Errorf("Save = %q, %v; want the commits pushed and no new commit", got, err)
		}
	})

	t.Run("AW-51_an_unreadable_unpushed_count_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{})
		r.Expect(unpushed, testutil.Reply{Stdout: "x\n"})
		if _, err := (GitBranchWork{Runner: r}).Save(t.Context(), p, treeA1, branchA1, "wip: run 1"); err == nil {
			t.Error("Save = nil, want an error for a garbled count")
		}
	})

	t.Run("CF-6_a_branch_behind_the_base_does_not_hold_it_and_a_garbled_count_is_an_error", func(t *testing.T) {
		for _, tc := range []struct {
			out     string
			want    bool
			wantErr bool
		}{{"0\n", true, false}, {"3\n", false, false}, {"x\n", false, true}} {
			r := testutil.NewRecordingRunner(t)
			r.Expect(git("fetch", "origin", p.Base, branchA1), testutil.Reply{})
			r.Expect(git("rev-list", "--count", "origin/"+branchA1+"..origin/"+p.Base), testutil.Reply{Stdout: tc.out})
			got, err := GitBranchWork{Runner: r}.ContainsBase(t.Context(), p, treeA1, branchA1)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("ContainsBase(count %q) = %v, %v; want %v, error %v", tc.out, got, err, tc.want, tc.wantErr)
			}
		}
	})

	t.Run("MG-43_the_first_parent_of_a_pure_base_merge_is_answered_and_anything_else_is_an_error", func(t *testing.T) {
		const (
			tree     = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
			forgeURL = "forge:a/b"
		)
		own := func(args ...string) []string {
			return append([]string{"git", "--git-dir=/state/purity/" + p.Name + ".git", "-c", "core.attributesFile=/dev/null"},
				args...)
		}
		url := []string{"git", "-C", p.Path, "remote", "get-url", rhOrigin}
		initRepo := own("init", "--quiet", "--bare", "--template=", "/state/purity/"+p.Name+".git")
		fetch := own("fetch", "--quiet", "--no-tags", "--", forgeURL, "+new:"+ownCommitRef)
		parents := own("rev-list", "--parents", "-n", "1", "new")
		broken := testutil.Reply{ExitCode: 128, Stderr: "fatal: offline"}
		fetched := func(r *testutil.RecordingRunner, out string) {
			r.Expect(url, testutil.Reply{Stdout: forgeURL + "\n"})
			r.Expect(initRepo, testutil.Reply{})
			r.Expect(fetch, testutil.Reply{})
			r.Expect(parents, testutil.Reply{Stdout: out})
		}
		offline := errors.New("forge offline")
		for name, tc := range map[string]struct {
			script func(r *testutil.RecordingRunner)
			base   baseAnswer
			want   string
			pure   bool // the error is ErrNotPure
		}{
			"pure": {want: goH0, base: baseAnswer{on: promptBase}, script: func(r *testutil.RecordingRunner) {
				fetched(r, "new h0 base\n")
				r.Expect(own(askMergeTree, "--write-tree", goH0, "base"), testutil.Reply{Stdout: tree + "\n"})
				r.Expect(own("rev-parse", "new^{tree}"), testutil.Reply{Stdout: tree + "\n"})
			}},
			"no_origin": {script: func(r *testutil.RecordingRunner) { r.Expect(url, broken) }},
			"no_repo": {script: func(r *testutil.RecordingRunner) {
				r.Expect(url, testutil.Reply{Stdout: forgeURL + "\n"})
				r.Expect(initRepo, broken)
			}},
			"no_fetch": {script: func(r *testutil.RecordingRunner) {
				r.Expect(url, testutil.Reply{Stdout: forgeURL + "\n"})
				r.Expect(initRepo, testutil.Reply{})
				r.Expect(fetch, broken)
			}},
			"no_parents": {script: func(r *testutil.RecordingRunner) {
				r.Expect(url, testutil.Reply{Stdout: forgeURL + "\n"})
				r.Expect(initRepo, testutil.Reply{})
				r.Expect(fetch, testutil.Reply{})
				r.Expect(parents, broken)
			}},
			"a_worker_commit": {pure: true, script: func(r *testutil.RecordingRunner) { fetched(r, "new h0\n") }},
			"off_the_base":    {pure: true, script: func(r *testutil.RecordingRunner) { fetched(r, "new h0 base\n") }},
			"no_forge_answer": {base: baseAnswer{on: promptBase, err: offline},
				script: func(r *testutil.RecordingRunner) { fetched(r, "new h0 base\n") }},
		} {
			r := testutil.NewRecordingRunner(t)
			tc.script(r)
			got, err := GitBranchWork{Runner: r, Own: &OwnRepos{Runner: r, Dir: "/state/purity", Base: tc.base}}.PureMerge(t.Context(), p, "new")
			if got != tc.want || (err == nil) != (tc.want != "") || errors.Is(err, ErrNotPure) != tc.pure {
				t.Errorf("%s: PureMerge = %q, %v; want %q, not pure %v", name, got, err, tc.want, tc.pure)
			}
			r.Done()
		}
		for name, own := range map[string]*OwnRepos{"no_repo": nil, "no_forge": {Dir: "/state/purity"}} {
			_, err := GitBranchWork{Runner: testutil.NewRecordingRunner(t), Own: own}.PureMerge(t.Context(), p, "new")
			if !errors.Is(err, errNoOwnRepo) {
				t.Errorf("%s: PureMerge = %v, want %v", name, err, errNoOwnRepo)
			}
		}
	})

	counts := [][]string{
		git("rev-list", "--count", "new..old"),
		git("rev-list", "--first-parent", "--no-merges", "--count", "old..new"),
		git("rev-list", "--first-parent", "--count", "old..new"),
		git("rev-list", "--count", "new", "--not", "old", "origin/"+p.Base),
	}
	onlyMerges := func(t *testing.T, replies ...testutil.Reply) (bool, error) {
		t.Helper()
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("fetch", "origin"), testutil.Reply{})
		for i, reply := range replies {
			r.Expect(counts[i], reply)
		}
		got, err := GitBranchWork{Runner: r}.OnlyMerges(t.Context(), p, treeA1, "old", "new")
		r.Done()
		return got, err
	}
	answers := func(out ...string) (replies []testutil.Reply) {
		for _, o := range out {
			replies = append(replies, testutil.Reply{Stdout: o + "\n"})
		}
		return replies
	}

	t.Run("MG-33_only_merge_commits_past_the_approved_head_count_as_a_base_merge", func(t *testing.T) {
		for _, tc := range []struct {
			out  []string
			want bool
		}{
			{[]string{"0", "0", "1", "1"}, true}, {[]string{"0", "0", "2", "2"}, true},
			{[]string{"0", "2"}, false}, {[]string{"1"}, false},
		} {
			got, err := onlyMerges(t, answers(tc.out...)...)
			if got != tc.want || err != nil {
				t.Errorf("OnlyMerges(counts %q) = %v, %v; want %v", tc.out, got, err, tc.want)
			}
		}
	})

	t.Run("MG-37_a_merge_of_a_branch_that_is_not_the_base_is_no_own_sync", func(t *testing.T) {
		if got, err := onlyMerges(t, answers("0", "0", "1", "3")...); got || err != nil {
			t.Errorf("OnlyMerges = %v, %v; want false, no error", got, err)
		}
	})

	t.Run("MG-37_an_unreadable_count_is_an_error", func(t *testing.T) {
		good := []string{"0", "0", "1", "1"}
		for i := range counts {
			for name, bad := range map[string]testutil.Reply{"x": {Stdout: "x\n"}, "exit_128": {ExitCode: 128}} {
				got, err := onlyMerges(t, append(answers(good[:i]...), bad)...)
				if got || err == nil || (name == "x" && !strings.Contains(err.Error(), "want a number")) {
					t.Errorf("count %d answering %s: OnlyMerges = %v, %v; want false and an error", i+1, name, got, err)
				}
			}
		}
	})

	t.Run("VF-57_a_path_git_does_not_track_is_untracked_and_an_unreadable_git_is_an_error", func(t *testing.T) {
		for _, tc := range []struct {
			out     string
			err     error
			want    bool
			wantErr bool
		}{{"internal/a/a_test.go\n", nil, true, false}, {"", nil, false, false}, {"", errors.New("not a repo"), false, true}} {
			r := testutil.NewRecordingRunner(t)
			r.Expect(git("ls-files", "--", "internal/a/a_test.go"), testutil.Reply{Stdout: tc.out, Err: tc.err})
			got, err := GitBranchWork{Runner: r}.Tracked(t.Context(), treeA1, "internal/a/a_test.go")
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("Tracked(%q, %v) = %v, %v; want %v, error %v", tc.out, tc.err, got, err, tc.want, tc.wantErr)
			}
		}
	})

	t.Run("AW-36_a_failed_push_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{Stdout: " M parse.go\n"})
		r.Expect(git("add", "-A"), testutil.Reply{})
		r.Expect(git("commit", "--no-verify", "-m", "wip: run 1"), testutil.Reply{})
		r.Expect(git("rev-parse", "--short", "HEAD"), testutil.Reply{Stdout: "def5678\n"})
		r.Expect(git("push", "--no-verify", "origin", "HEAD:refs/heads/feat/a1"),
			testutil.Reply{ExitCode: 1, Stderr: "rejected"})
		var exit *runtime.ExitError
		if _, err := (GitBranchWork{Runner: r}).Save(t.Context(), p, treeA1, branchA1, "wip: run 1"); !errors.As(err,
			&exit) {
			t.Errorf("Save = %v, want the exit error", err)
		}
	})

	t.Run("AW-36_no_branch_is_ErrNoBranch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		if _, err := (GitBranchWork{Runner: r}).Save(t.Context(), p, treeA1, "", "wip"); !errors.Is(err, ErrNoBranch) {
			t.Errorf("Save = %v, want ErrNoBranch", err)
		}
	})

	t.Run("AW-35_the_log_lists_the_commits_and_the_diff_stat_against_the_base", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("log", "--max-count="+strconv.Itoa(MaxHandoverCommits), "--format=%h %s",
			"origin/"+baseMain+"..HEAD", "--"), testutil.Reply{Stdout: "def5678 wip: run 1\nabc1234 parse the header\n"})
		r.Expect(git("diff", "--stat", "origin/"+baseMain+"...HEAD", "--"),
			testutil.Reply{Stdout: " parse.go | 3 ++-\n 1 file changed\n"})
		got, err := GitBranchWork{Runner: r}.Log(t.Context(), p, treeA1)
		if err != nil {
			t.Fatal(err)
		}
		want := BranchLog{Commits: []string{"def5678 wip: run 1", commitParse},
			Stat: " parse.go | 3 ++-\n 1 file changed"}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("log (-want +got):\n%s", d)
		}
	})

	t.Run("AW-35_a_failed_log_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git("log", "--max-count="+strconv.Itoa(MaxHandoverCommits), "--format=%h %s",
			"origin/"+baseMain+"..HEAD", "--"), testutil.Reply{ExitCode: 128, Stderr: "bad revision"})
		var exit *runtime.ExitError
		if _, err := (GitBranchWork{Runner: r}).Log(t.Context(), p, treeA1); !errors.As(err, &exit) {
			t.Errorf("Log = %v, want the exit error", err)
		}
	})
}

// see SCENARIOS SC-27, SP-36
// The files the salvager tests change.
const (
	fileA = "a.go"
	fileB = "b.go"
	fileC = "c.go"
)

func TestGitSalvager(t *testing.T) {
	p := testConfig().Projects[0]
	git := func(args ...string) []string { return append([]string{gitBin, "-C", treeA1}, args...) }
	committed := git("diff", "--name-only", "origin/"+p.Base+"...HEAD", "--")
	dirty := git("diff", "--name-only", "HEAD", "--")
	untracked := git("ls-files", "--others", "--exclude-standard")
	status := git("status", "--porcelain")
	past := git("rev-list", "--count", "origin/"+p.Base+"..HEAD")
	const msg = "wip: cancelled"
	push := git("push", "--no-verify", "origin", "HEAD:refs/heads/"+wipA1)

	t.Run("SC-27_changed_lists_committed_uncommitted_and_untracked_files_once", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(committed, testutil.Reply{Stdout: fileB + "\n" + fileA + "\n"})
		r.Expect(dirty, testutil.Reply{Stdout: fileA + "\n"})
		r.Expect(untracked, testutil.Reply{Stdout: fileC + "\n"})
		got, err := GitBranchWork{Runner: r}.Changed(t.Context(), p, treeA1)
		r.Done()
		if d := cmp.Diff([]string{fileA, fileB, fileC}, got); err != nil || d != "" {
			t.Errorf("Changed = %v, %v (-want +got):\n%s", got, err, d)
		}
	})
	t.Run("SC-27_an_unreadable_diff_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(committed, testutil.Reply{ExitCode: 128})
		if _, err := (GitBranchWork{Runner: r}).Changed(t.Context(), p, treeA1); err == nil {
			t.Error("Changed with an unreadable diff = nil, want an error")
		}
	})
	t.Run("SP-36_uncommitted_work_is_committed_and_pushed_to_the_wip_branch", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{Stdout: " M " + fileA + "\n"})
		r.Expect(git("add", "-A"), testutil.Reply{})
		r.Expect(git("commit", "--no-verify", "-m", msg), testutil.Reply{})
		r.Expect(past, testutil.Reply{Stdout: "2\n"})
		r.Expect(push, testutil.Reply{})
		pushed, err := GitBranchWork{Runner: r}.Salvage(t.Context(), p, treeA1, wipA1, msg)
		r.Done()
		if err != nil || !pushed {
			t.Errorf("Salvage = %v, %v; want pushed", pushed, err)
		}
	})
	t.Run("SP-36_a_clean_tree_without_commits_pushes_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(status, testutil.Reply{})
		r.Expect(past, testutil.Reply{Stdout: "0\n"})
		pushed, err := GitBranchWork{Runner: r}.Salvage(t.Context(), p, treeA1, wipA1, msg)
		r.Done()
		if err != nil || pushed {
			t.Errorf("Salvage = %v, %v; want nothing pushed", pushed, err)
		}
	})
	t.Run("SP-36_a_failed_git_step_is_an_error", func(t *testing.T) {
		for name, script := range map[string][][2]any{
			"status":   {{status, testutil.Reply{ExitCode: 128}}},
			"commit":   {{status, testutil.Reply{Stdout: "?? x\n"}}, {git("add", "-A"), testutil.Reply{ExitCode: 1}}},
			"count":    {{status, testutil.Reply{}}, {past, testutil.Reply{ExitCode: 128}}},
			"garbled":  {{status, testutil.Reply{}}, {past, testutil.Reply{Stdout: "many"}}},
			"rejected": {{status, testutil.Reply{}}, {past, testutil.Reply{Stdout: "1"}}, {push, testutil.Reply{ExitCode: 1}}},
		} {
			r := testutil.NewRecordingRunner(t)
			for _, s := range script {
				r.Expect(s[0].([]string), s[1].(testutil.Reply))
			}
			if pushed, err := (GitBranchWork{Runner: r}).Salvage(t.Context(), p, treeA1, wipA1, msg); err == nil || pushed {
				t.Errorf("%s: Salvage = %v, %v; want an error", name, pushed, err)
			}
		}
	})
}
