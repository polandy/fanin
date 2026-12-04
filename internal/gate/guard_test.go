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
		{"unguarded_file", guarded, onePatch(mainGo, "-a\n+b\n"), []string{mainGo}, false},
		{"owner_go", func(t gate.Target) gate.Target { t = guarded(t); t.GuardGo = true; return t }, loose, []string{guardFile}, false},
		{"no_guard_paths", func(t gate.Target) gate.Target { return t }, loose, []string{guardFile}, false},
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
		if _, err := gate.Read(context.Background(), ff, guarded(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}
