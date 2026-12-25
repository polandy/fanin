package gate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const (
	guardFile = "quality/baseline.yaml"
	makefile  = "Makefile"
	mainGo    = "main.go"
	forgeGH   = "github"
	forgeGT   = "gitea"
)

// patchForge is a fakeForge that also reads patches.
type patchForge struct {
	*fakeForge
	patches []forge.FilePatch
	err     error
	calls   int
}

func (p *patchForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	p.calls++
	return p.patches, p.err
}

func guarded(t gate.Target) gate.Target {
	t.GuardPaths = []string{"quality/**", makefile}
	return t
}

func onePatch(file, body string) []forge.FilePatch {
	return []forge.FilePatch{{Path: file, Patch: "@@ -1 +1 @@\n" + body}}
}

func readGuard(t *testing.T, pf *patchForge, tg gate.Target) (gate.Result, error) {
	t.Helper()
	return gate.Read(context.Background(), pf, tg)
}

// TestQL6GateLoosening: a green PR whose diff loosens a guarded file is RED with cause owner on both forges.
func TestQL6GateLoosening(t *testing.T) {
	tests := []struct {
		name, file, body, reason string
	}{
		{"baseline_up", guardFile, "-max: 10\n+max: 12\n", "guarded file quality/baseline.yaml: baseline up: max: 12"},
		{"rule_disabled", guardFile, "+  disable: true\n", "guarded file quality/baseline.yaml: rule disabled: disable: true"},
		{"exception_added", makefile, "+\tgo vet # nolint\n", "guarded file " + makefile + ": exception added: go vet # nolint"},
		{"step_removed", makefile, "-\tgo vet ./...\n", "guarded file " + makefile + ": check step removed: go vet ./..."},
		{"ambiguous", guardFile, "+foo: bar\n", "guarded file quality/baseline.yaml: ambiguous change: foo: bar"},
	}
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH: {openPR(), githubTarget()},
		forgeGT: {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
	}
	for fname, fg := range forges {
		for _, tc := range tests {
			t.Run(fname+"_"+tc.name, func(t *testing.T) {
				ff := answer(fg.pr)
				ff.files = []string{tc.file}
				pf := &patchForge{fakeForge: ff, patches: onePatch(tc.file, tc.body)}
				got, err := readGuard(t, pf, guarded(fg.target))
				if err != nil {
					t.Fatal(err)
				}
				want := redAt(gate.CauseOwner, tc.reason, gate.GuardNeedsGo)
				if tc.name == "ambiguous" {
					want = checkableAt([]string{tc.file}, tc.reason, gate.GuardNeedsGo)
				}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Fatalf("verdict (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// TestQL6GatePasses: tightening, an unguarded file, the owner's go and no guard paths leave the verdict green.
func TestQL6GatePasses(t *testing.T) {
	loose := onePatch(guardFile, "-max: 10\n+max: 12\n")
	tests := []struct {
		name    string
		tg      func(gate.Target) gate.Target
		patches []forge.FilePatch
		files   []string
		reads   bool
	}{
		{"tightening", guarded, onePatch(guardFile, "-max: 12\n+max: 10\n"), []string{guardFile}, true},
		{"unguarded_file", guarded, onePatch(mainGo, "-a\n+b\n"), []string{mainGo}, true},
		{"owner_go", func(t gate.Target) gate.Target { t = guarded(t); t.GuardGo = true; return t }, loose, []string{guardFile}, false},
		{"no_guard_paths", func(t gate.Target) gate.Target { return t }, loose, []string{guardFile}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ff := answer(openPR())
			ff.files = tc.files
			pf := &patchForge{fakeForge: ff, patches: tc.patches}
			got, err := readGuard(t, pf, tc.tg(githubTarget()))
			if err != nil || !got.Verdict.IsGreen() {
				t.Fatalf("Read = %v, %v; want green", got, err)
			}
			if (pf.calls > 0) != tc.reads {
				t.Errorf("patch reads = %d, want reads=%v", pf.calls, tc.reads)
			}
		})
	}
}

// TestQL6GateRedFirst: a CI red keeps its own cause and reads no patch.
func TestQL6GateRedFirst(t *testing.T) {
	pf := &patchForge{fakeForge: answer(openPR(check("ci", forge.CheckFailure, 0), review(forge.CheckSuccess, 1, "")))}
	got, err := readGuard(t, pf, guarded(githubTarget()))
	if err != nil || got.Cause != gate.CauseCI || pf.calls != 0 {
		t.Fatalf("Read = %v, %v, %d patch reads; want a CI red without reading", got, err, pf.calls)
	}
}

// TestQL6GateUnreadable: a diff the gate cannot read is an error, never a pass.
func TestQL6GateUnreadable(t *testing.T) {
	t.Run("patches_fail", func(t *testing.T) {
		ff := answer(openPR())
		ff.files = []string{guardFile}
		pf := &patchForge{fakeForge: ff, err: forge.ErrNetwork}
		if _, err := readGuard(t, pf, guarded(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("files_fail", func(t *testing.T) {
		ff := answer(openPR())
		ff.filesErr = forge.ErrNetwork
		pf := &patchForge{fakeForge: ff}
		if _, err := readGuard(t, pf, guarded(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("forge_cannot_read_patches", func(t *testing.T) {
		ff := answer(openPR())
		ff.files = []string{guardFile}
		if _, err := gate.Read(context.Background(), noDiffs{ff}, guarded(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}

const (
	listFile = "quality/eslint-suppressions.json"
	mergeSHA = "0000base"
	bigList  = `{"a.ts":{"r":{"count":3}},"b.ts":{"r":{"count":1}}}`
	lessList = `{"a.ts":{"r":{"count":2}}}`
	moreList = `{"a.ts":{"r":{"count":4}},"b.ts":{"r":{"count":1}}}`
)

// listForge is a patchForge that also reads files by ref and the merge base.
type listForge struct {
	*patchForge
	// at holds the suppression list per ref; a missing ref is ErrNotFound.
	at       map[string]string
	fileErr  map[string]error
	mergeErr error
}

func (l *listForge) File(_ context.Context, _, ref, path string) ([]byte, error) {
	if err := l.fileErr[ref]; err != nil {
		return nil, err
	}
	body, ok := l.at[ref]
	if !ok || path != listFile {
		return nil, forge.ErrNotFound
	}
	return append([]byte(nil), body...), nil // nil for an empty file
}

func (l *listForge) MergeBase(_ context.Context, gotRepo string, gotNumber int, head string) (string, error) {
	if gotRepo != repo || gotNumber != number || head != headSHA {
		return "", forge.ErrInvalidRequest
	}
	return mergeSHA, l.mergeErr
}

// newListForge changes the list from before to after, where the tip of the base branch holds the smallest list.
func newListForge(before, after string) *listForge {
	ff := answer(openPR())
	ff.files = []string{listFile}
	return &listForge{patchForge: &patchForge{fakeForge: ff, patches: onePatch(listFile, "-  \"b.ts\": {\n")},
		at: map[string]string{mergeSHA: before, headSHA: after, base: "{}"}}
}

func readList(r gate.Reader) (gate.Result, error) {
	return gate.Read(context.Background(), r, guarded(githubTarget()))
}

// TestQL6GateSuppressions: a guarded suppression list is judged by its content at the merge base and the head.
func TestQL6GateSuppressions(t *testing.T) {
	t.Run("a_shrinking_list_stays_green", func(t *testing.T) {
		if got, err := readList(newListForge(bigList, lessList)); err != nil || !got.Verdict.IsGreen() {
			t.Fatalf("Read = %v, %v; want green", got, err)
		}
	})
	t.Run("a_deleted_list_stays_green", func(t *testing.T) {
		f := newListForge(bigList, "")
		delete(f.at, headSHA)
		if got, err := readList(f); err != nil || !got.Verdict.IsGreen() {
			t.Fatalf("Read = %v, %v; want green", got, err)
		}
	})
	holds := func(name string, f *listForge, want gate.Result) {
		t.Run(name, func(t *testing.T) {
			got, err := readList(f)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("verdict (-want +got):\n%s", diff)
			}
		})
	}
	red := func(name string, f *listForge, reason string) {
		holds(name, f, redAt(gate.CauseOwner, reason, gate.GuardNeedsGo))
	}
	checkable := func(name string, f *listForge, reason string) {
		holds(name, f, checkableAt([]string{listFile}, reason, gate.GuardNeedsGo))
	}
	red("a_growing_list_needs_the_owner", newListForge(bigList, moreList),
		"guarded file "+listFile+`: baseline up: "a.ts" "r": count 3 -> 4`)
	checkable("an_empty_file_is_ambiguous", newListForge(bigList, ""),
		"guarded file "+listFile+": ambiguous change: suppression list at the head: not valid JSON: EOF")
	fresh := newListForge("", lessList)
	delete(fresh.at, mergeSHA)
	red("a_new_list_needs_the_owner", fresh, "guarded file "+listFile+`: exception added: "a.ts" "r": count 0 -> 2`)
	// The fake answers the link's target, as the GitHub contents API does.
	link := newListForge(bigList, lessList)
	link.patches = []forge.FilePatch{{Path: listFile, Patch: "@@ -1 +0,0 @@\n-{}\n"},
		{Path: listFile, Patch: "@@ -0,0 +1 @@\n+list.json\n", Irregular: true}}
	checkable("a_list_replaced_by_a_symlink_is_ambiguous", link,
		"guarded file "+listFile+": ambiguous change: the suppression list is or was no regular file")
	renamed, err := forge.SplitDiff("diff --git a/x.json b/" + listFile + "\nsimilarity index 100%\n" +
		"rename from x.json\nrename to " + listFile + "\n")
	if err != nil {
		t.Fatal(err)
	}
	moved := newListForge("", "{}")
	delete(moved.at, mergeSHA)
	moved.patches = renamed
	red("a_list_from_a_pure_rename_is_ambiguous", moved,
		"guarded file "+listFile+": ambiguous change: the diff does not show whether the suppression list is a regular file")
	dir := newListForge(bigList, "")
	delete(dir.at, headSHA)
	dir.files = append(dir.files, "quality")
	dir.patches = append(dir.patches, onePatch("quality", "+# x\n")...)
	checkable("a_list_whose_directory_became_a_file_is_ambiguous", dir,
		"guarded file "+listFile+": ambiguous change: quality above the suppression list is now a file or symlink")
	hidden := newListForge(bigList, lessList)
	hidden.patches = onePatch(mainGo, "+a\n")
	red("a_list_missing_from_the_diff_is_ambiguous", hidden,
		"guarded file "+listFile+": ambiguous change: the suppression list is missing from the diff")
	mixed := newListForge(bigList, lessList)
	mixed.files = []string{listFile, guardFile}
	mixed.patches = append(mixed.patches, onePatch(guardFile, "-max: 10\n+max: 12\n")...)
	red("a_loosened_config_beside_a_shrinking_list_needs_the_owner", mixed,
		"guarded file "+guardFile+": baseline up: max: 12")
}

// TestQL6GateSuppressionsUnreadable: a list the gate cannot read is an error, never a pass.
func TestQL6GateSuppressionsUnreadable(t *testing.T) {
	limited := errors.Join(forge.ErrRateLimited)
	tests := []struct {
		name string
		brk  func(*listForge)
		want error
	}{
		{"diff_fails", func(f *listForge) { f.err = forge.ErrNetwork }, forge.ErrNetwork},
		{"merge_base_fails", func(f *listForge) { f.mergeErr = forge.ErrNetwork }, forge.ErrNetwork},
		{"merge_base_rate_limited", func(f *listForge) { f.mergeErr = limited }, forge.ErrRateLimited},
		{"before_fails", func(f *listForge) { f.fileErr = map[string]error{mergeSHA: forge.ErrNetwork} }, forge.ErrNetwork},
		{"after_fails", func(f *listForge) { f.fileErr = map[string]error{headSHA: forge.ErrNetwork} }, forge.ErrNetwork},
		{"after_rate_limited", func(f *listForge) { f.fileErr = map[string]error{headSHA: limited} }, forge.ErrRateLimited},
		{"on_neither_side", func(f *listForge) { f.at = nil }, gate.ErrUnreadable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newListForge(bigList, lessList)
			tc.brk(f)
			if _, err := readList(f); !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want ErrUnreadable and %v", err, tc.want)
			}
		})
	}
}

// TestQL6GateSuppressionsWithoutReads: a forge without file reads judges the lines; one without a merge base is unreadable.
func TestQL6GateSuppressionsWithoutReads(t *testing.T) {
	t.Run("no_file_reads", func(t *testing.T) {
		f := newListForge(bigList, lessList)
		got, err := readList(f.patchForge)
		if err != nil || got.Cause != gate.CauseOwner || f.calls != 1 {
			t.Fatalf("Read = %v, %v, %d diff reads; want the line-by-line RED", got, err, f.calls)
		}
	})
	t.Run("no_merge_base", func(t *testing.T) {
		f := newListForge(bigList, lessList)
		r := struct {
			*patchForge
			forge.FileReader
		}{f.patchForge, f}
		if _, err := readList(r); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}
