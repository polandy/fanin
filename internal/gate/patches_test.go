package gate_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// see SCENARIOS QL-62
func TestQL62QuotedPaths(t *testing.T) {
	read := func(t *testing.T, file, quoted, mode string) gate.Result {
		t.Helper()
		patches, err := forge.SplitDiff(fmt.Sprintf("diff --git \"a/%[1]s\" \"b/%[1]s\"\n%[2]s", quoted, mode))
		if err != nil {
			t.Fatal(err)
		}
		f := clearForge(openPR(), "")
		f.files, f.patches = []string{file}, patches
		return readClear(t, f, timed(githubTarget()))
	}
	for name, mode := range map[string]string{
		"added":   "new file mode 100644\nindex 0..1\n",
		"edited":  "index 1..2 100644\n",
		"deleted": "deleted file mode 100644\nindex 1..0\n",
	} {
		t.Run("QL-62 a non-ASCII file is green/"+name, func(t *testing.T) {
			if got := read(t, "docs/über.md", `docs/\303\274ber.md`, mode); !got.Verdict.IsGreen() {
				t.Errorf("Read = %+v; want green", got)
			}
		})
		t.Run("QL-62 a protected non-ASCII file is held/"+name, func(t *testing.T) {
			got := read(t, "secrets/über.yaml", `secrets/\303\274ber.yaml`, mode)
			wantResult(t, redAt(gate.CauseOwner, protected+"secrets/über.yaml", gate.ProtectedNeedGo), got)
		})
	}
}

// largeForge refuses the diff for its size and lists the changed files instead.
type largeForge struct {
	*ownerPatchForge
	changes []forge.FileChange
	listErr error
}

func (f *largeForge) CompleteFiles(context.Context, string, int) ([]forge.FileChange, error) {
	return f.changes, f.listErr
}

func large(changes ...forge.FileChange) *largeForge {
	f := &largeForge{ownerPatchForge: clearForge(openPR(), fullList), changes: changes}
	f.patchErr = fmt.Errorf("%w: HTTP 406", forge.ErrTooLarge)
	for _, c := range changes {
		f.files = append(f.files, c.Path)
	}
	return f
}

// see SCENARIOS QL-64
func TestQL64LargeDiff(t *testing.T) {
	guardedFile := "guarded file " + makefile + ": "
	noDiff := guardedFile + "ambiguous change: no diff available"
	tests := map[string]struct {
		change forge.FileChange
		want   gate.Result
	}{
		"a workflow file": {forge.FileChange{Path: workflow},
			redAt(gate.CauseOwner, protected+workflow, gate.ProtectedNeedGo)},
		"a workflow file renamed away": {forge.FileChange{Path: "docs/old.txt", From: workflow},
			redAt(gate.CauseOwner, protected+workflow, gate.ProtectedNeedGo)},
		"a build file": {forge.FileChange{Path: makefile}, redAt(gate.CauseOwner, noDiff, gate.GuardNeedsGo)},
		"a build file renamed away": {forge.FileChange{Path: "docs/old.txt", From: makefile},
			redAt(gate.CauseOwner, guardedFile+"moved away", gate.GuardNeedsGo)},
	}
	for name, tc := range tests {
		t.Run("QL-64 "+name+" is held", func(t *testing.T) {
			got := readClear(t, large(forge.FileChange{Path: mainGo}, tc.change), timed(githubTarget()))
			wantResult(t, tc.want, got)
		})
	}
	t.Run("QL-64 a file of the project's guard_paths is held", func(t *testing.T) {
		got := readClear(t, large(forge.FileChange{Path: "quality/x.yml"}), guarded(githubTarget()))
		wantResult(t, redAt(gate.CauseOwner, "guarded file quality/x.yml: ambiguous change: no diff available",
			gate.GuardNeedsGo), got)
	})
	t.Run("QL-64 a file on an owner path is held", func(t *testing.T) {
		got := readClear(t, large(forge.FileChange{Path: movedTo, From: movedFrom}), ownerTarget(githubTarget()))
		if got.Cause != gate.CauseOwner || got.Checkable {
			t.Errorf("Read = %+v; want RED, the owner's alone", got)
		}
	})
	t.Run("QL-64 a shared file on an owner path is held, no diff shows that it is only tightened", func(t *testing.T) {
		f := large(forge.FileChange{Path: scenarioOpen})
		f.contents = map[string]string{ownerList: sharedList, scenarioOpen: "a\nb\n"}
		got := readClear(t, f, sharedTarget(githubTarget()))
		wantResult(t, redAt(gate.CauseOwner, "changes owner paths: "+scenarioOpen, gate.OwnerPathsNeedGo), got)
	})
	t.Run("QL-64 a PR without such a file that changes more than tests and docs is green", func(t *testing.T) {
		f := large(forge.FileChange{Path: mainGo}, forge.FileChange{Path: "b.go", From: "a.go"}, forge.FileChange{Path: specTS})
		if got := readClear(t, f, timed(ownerTarget(guarded(githubTarget())))); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
}

// see SCENARIOS QL-64
func TestQL64TimingNotJudged(t *testing.T) {
	spec, doc := forge.FileChange{Path: specTS}, forge.FileChange{Path: docFile}
	want := redAt(gate.CauseOwner, gate.TimingNotJudged)
	for name, changes := range map[string][]forge.FileChange{
		"tests": {spec}, "tests and docs": {doc, spec}, "docs": {doc}, "a file moved onto a test": {{Path: specTS, From: mainGo}},
	} {
		t.Run("QL-64 a PR of only "+name+" is held as not judged", func(t *testing.T) {
			wantResult(t, want, readClear(t, large(changes...), timed(githubTarget())))
		})
	}
	t.Run("QL-64 one RED names the other findings too", func(t *testing.T) {
		f := large(spec, forge.FileChange{Path: "docs/old.md", From: workflow})
		wantResult(t, redAt(gate.CauseOwner, protected+workflow, gate.ProtectedNeedGo, gate.TimingNotJudged),
			readClear(t, f, timed(githubTarget())))
	})
	t.Run("QL-64 a cleared head does not release it", func(t *testing.T) {
		tg := timed(githubTarget())
		tg.GuardCleared = headSHA
		wantResult(t, want, readClear(t, large(spec), tg))
	})
	t.Run("QL-64 the owner's go releases it", func(t *testing.T) {
		tg := timed(githubTarget())
		tg.GuardGo = true
		if got := readClear(t, large(spec), tg); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
	t.Run("QL-64 the review comes before the owner", func(t *testing.T) {
		f := large(spec)
		f.reads = answer(openPR(check("ci", forge.CheckSuccess, 0))).reads
		if got := readClear(t, f, timed(githubTarget())); got.Cause != gate.CauseNoReview {
			t.Errorf("Read = %+v; want RED for the missing review", got)
		}
	})
	t.Run("QL-64 without the timing check nothing is held", func(t *testing.T) {
		if got := readClear(t, large(spec), githubTarget()); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
}

// see SCENARIOS QL-64
func TestQL64Unreadable(t *testing.T) {
	broken := large(forge.FileChange{Path: mainGo})
	broken.listErr = forge.ErrNetwork
	for name, tc := range map[string]struct {
		r    gate.Reader
		want error
	}{
		"a list that cannot be read":          {broken, forge.ErrNetwork},
		"an empty list":                       {large(), forge.ErrTooLarge},
		"a forge without a complete list":     {large(forge.FileChange{Path: mainGo}).ownerPatchForge, forge.ErrTooLarge},
		"a guarded file the list leaves out":  {missing(), gate.ErrUnreadable},
		"another diff error reads no listing": {failed(), forge.ErrNetwork},
	} {
		t.Run("QL-64 "+name+" is an error", func(t *testing.T) {
			_, err := gate.Read(context.Background(), tc.r, githubTarget())
			if !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want ErrUnreadable wrapping %v", err, tc.want)
			}
		})
	}
}

func missing() gate.Reader {
	f := large(forge.FileChange{Path: mainGo})
	f.files = append(f.files, makefile)
	return f
}

func failed() gate.Reader {
	f := large(forge.FileChange{Path: mainGo})
	f.patchErr = forge.ErrNetwork
	return f
}
