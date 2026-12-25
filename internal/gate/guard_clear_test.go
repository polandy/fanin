package gate_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const (
	checkGo     = "internal/sched/loop.go"
	splitList   = "internal/gate/\n[checkable]\ninternal/sched/\n"
	ambiguous   = "+foo: bar\n"
	tightening  = "-max: 12\n+max: 10\n"
	plainEdit   = "+a\n"
	workflow    = ".github/workflows/ci.yml"
	otherHead   = "0123feed"
	ownerReason = "changes owner paths: "
)

// change is one edited file of a PR.
type change struct{ file, body string }

// clearForge is a forge whose PR makes changes, with list as the owner-path list on the base.
func clearForge(pr forge.PR, list string, changes ...change) *ownerPatchForge {
	f := &ownerPatchForge{fileForge: &fileForge{fakeForge: answer(pr), contents: listing(list)}}
	for _, c := range changes {
		f.files = append(f.files, c.file)
		f.patches = append(f.patches, onePatch(c.file, c.body)...)
	}
	return f
}

// clearTarget reads both guard settings with cleared as the head the second check cleared.
func clearTarget(cleared string, guard ...string) gate.Target {
	tg := ownerTarget(githubTarget())
	tg.GuardPaths, tg.GuardCleared = guard, cleared
	return tg
}

func readClear(t *testing.T, f gate.Reader, tg gate.Target) gate.Result {
	t.Helper()
	got, err := gate.Read(context.Background(), f, tg)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantResult(t *testing.T, want, got gate.Result) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("verdict (-want +got):\n%s", diff)
	}
}

// checkableAt is redAt for a PR whose files the second check may judge.
func checkableAt(files []string, reasons ...string) gate.Result {
	res := redAt(gate.CauseOwner, reasons...)
	res.Checkable, res.GuardFiles = true, files
	return res
}

// see SCENARIOS QL-55
func TestQL55Checkable(t *testing.T) {
	code := change{checkGo, "+// nolint: a word the config detector would call an exception\n"}
	t.Run("QL-55 a checkable path without a verdict is RED, cause owner, checkable", func(t *testing.T) {
		got := readClear(t, clearForge(openPR(), splitList, code, change{mainGo, plainEdit}), clearTarget(""))
		wantResult(t, checkableAt([]string{checkGo}, ownerReason+checkGo, gate.OwnerPathsNeedGo), got)
	})
	t.Run("QL-55 an ambiguous change of a guard path is checkable", func(t *testing.T) {
		tg := clearTarget("", guardFile)
		tg.OwnerPathsFile = ""
		got := readClear(t, clearForge(openPR(), "", change{guardFile, ambiguous + "+baz: qux\n"}), tg)
		wantResult(t, checkableAt([]string{guardFile}, "guarded file "+guardFile+": ambiguous change: foo: bar",
			"guarded file "+guardFile+": ambiguous change: baz: qux", gate.GuardNeedsGo), got)
	})
	t.Run("QL-55 both settings name their files, owner paths first and each file once", func(t *testing.T) {
		f := clearForge(openPR(), splitList, change{guardFile, ambiguous}, change{checkGo, ambiguous})
		got := readClear(t, f, clearTarget("", guardFile, checkGo))
		wantResult(t, checkableAt([]string{checkGo, guardFile}, ownerReason+checkGo, gate.OwnerPathsNeedGo,
			"guarded file "+guardFile+": ambiguous change: foo: bar",
			"guarded file "+checkGo+": ambiguous change: foo: bar", gate.GuardNeedsGo), got)
	})
	t.Run("QL-55 a tightened guard path is not among the files to check", func(t *testing.T) {
		f := clearForge(openPR(), splitList, code, change{guardFile, tightening})
		got := readClear(t, f, clearTarget("", guardFile))
		wantResult(t, checkableAt([]string{checkGo}, ownerReason+checkGo, gate.OwnerPathsNeedGo), got)
	})
}

// see SCENARIOS QL-55
func TestQL55ClearedHead(t *testing.T) {
	changes := []change{{checkGo, plainEdit}, {guardFile, ambiguous}}
	giteaPR := openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, ""))
	draftPR := openPR()
	draftPR.Draft = true
	for name, tc := range map[string]struct {
		pr   forge.PR
		kind forge.Kind
	}{
		"QL-55 the cleared head is green/github":     {openPR(), forge.KindGitHub},
		"QL-55 the cleared head is green/gitea":      {giteaPR, forge.KindGitea},
		"QL-55 a cleared draft keeps its draft mark": {draftPR, forge.KindGitHub},
	} {
		t.Run(name, func(t *testing.T) {
			plain := githubTarget()
			plain.Kind = tc.kind
			want := readClear(t, clearForge(tc.pr, splitList, changes...), plain)
			if !want.Verdict.IsGreen() || want.Title != title || want.Draft != tc.pr.Draft {
				t.Fatalf("unguarded Read = %+v; want green with title and draft mark", want)
			}
			held, cleared := clearTarget("", guardFile), clearTarget(headSHA, guardFile)
			held.Kind, cleared.Kind = tc.kind, tc.kind
			if got := readClear(t, clearForge(tc.pr, splitList, changes...), held); !got.Checkable {
				t.Fatalf("Read without a verdict = %+v; want checkable", got)
			}
			wantResult(t, want, readClear(t, clearForge(tc.pr, splitList, changes...), cleared))
		})
	}
}

// see SCENARIOS QL-56
func TestQL56OtherHead(t *testing.T) {
	t.Run("QL-56 a verdict for another head clears nothing", func(t *testing.T) {
		got := readClear(t, clearForge(openPR(), splitList, change{checkGo, plainEdit}), clearTarget(otherHead))
		wantResult(t, checkableAt([]string{checkGo}, ownerReason+checkGo, gate.OwnerPathsNeedGo), got)
	})
	t.Run("QL-56 two empty heads clear nothing", func(t *testing.T) {
		pr := openPR()
		pr.HeadSHA = ""
		got := readClear(t, clearForge(pr, splitList, change{checkGo, plainEdit}), clearTarget(""))
		want := checkableAt([]string{checkGo}, ownerReason+checkGo, gate.OwnerPathsNeedGo)
		want.Head = ""
		wantResult(t, want, got)
	})
}

// wantOwnerOnly reads the PR with its head cleared and asserts that only the owner releases it.
func wantOwnerOnly(t *testing.T, f *ownerPatchForge, tg gate.Target, reasons ...string) {
	t.Helper()
	tg.GuardCleared = headSHA
	wantResult(t, redAt(gate.CauseOwner, reasons...), readClear(t, f, tg))
}

// see SCENARIOS QL-56
func TestQL56OwnerOnlyFile(t *testing.T) {
	code := change{checkGo, plainEdit}
	const name = "QL-56 one owner-only file beside a checkable one is not checkable, also with a cleared head"
	for _, file := range []string{gateGo, ownerList} {
		t.Run(name+"/"+file, func(t *testing.T) {
			f := clearForge(openPR(), splitList, code, change{file, plainEdit})
			wantOwnerOnly(t, f, clearTarget(""), ownerReason+checkGo+", "+file, gate.OwnerPathsNeedGo)
		})
	}
	t.Run(name+"/no_section", func(t *testing.T) {
		wantOwnerOnly(t, clearForge(openPR(), "internal/sched/\n", code), clearTarget(""),
			ownerReason+checkGo, gate.OwnerPathsNeedGo)
	})
	t.Run(name+"/unusable_list", func(t *testing.T) {
		f := clearForge(openPR(), splitList, change{guardFile, ambiguous})
		f.contents = nil
		wantOwnerOnly(t, f, clearTarget("", guardFile),
			"owner path list "+ownerList+" not found on "+base+"; add it or drop gate.owner_paths_file",
			gate.OwnerPathsNeedGo, "guarded file "+guardFile+": ambiguous change: foo: bar", gate.GuardNeedsGo)
	})
	t.Run(name+"/checkable_path_moved_away", func(t *testing.T) {
		f := clearForge(openPR(), splitList, code)
		f.patches[0].From = "internal/sched/old.go"
		wantOwnerOnly(t, f, clearTarget(""), ownerReason+checkGo+", internal/sched/old.go", gate.OwnerPathsNeedGo)
	})
	t.Run(name+"/guard_path_moved_away", func(t *testing.T) {
		f := clearForge(openPR(), splitList, code)
		f.patches[0].From = guardFile
		wantOwnerOnly(t, f, clearTarget("", guardFile), ownerReason+checkGo, gate.OwnerPathsNeedGo,
			"guarded file "+guardFile+": moved away", gate.GuardNeedsGo)
	})
}

// see SCENARIOS QL-56
func TestQL56DefiniteLoosening(t *testing.T) {
	for name, tc := range map[string]struct{ body, reason string }{
		"baseline_up":     {"-max: 10\n+max: 12\n", "baseline up: max: 12"},
		"rule_disabled":   {"+disable: true\n", "rule disabled: disable: true"},
		"exception_added": {"+skip: x\n", "exception added: skip: x"},
		"step_removed":    {"-\tgo vet ./...\n", "check step removed: go vet ./..."},
		"no_diff":         {"", "ambiguous change: no diff available"},
	} {
		t.Run("QL-56 a definite loosening is RED although the head is cleared/"+name, func(t *testing.T) {
			f := clearForge(openPR(), splitList, change{checkGo, plainEdit}, change{guardFile, tc.body})
			if tc.body == "" {
				f.patches[1].Patch = ""
			}
			wantOwnerOnly(t, f, clearTarget("", guardFile), ownerReason+checkGo, gate.OwnerPathsNeedGo,
				"guarded file "+guardFile+": "+tc.reason, gate.GuardNeedsGo)
		})
	}
}

// fixedReasons are the reasons the fixed protected paths add for an ambiguous change of file, before and after those
// of the owner-path list (SCENARIOS QL-57, QL-58).
func fixedReasons(file string) (before, after []string) {
	switch file {
	case workflow, ".gitea/workflows/ci.yml", ".forgejo/workflows/ci.yml", "secrets/a":
		before = []string{protected + file, gate.ProtectedNeedGo}
	case agentConfig, "scripts/check-x.sh", verifyScript, "scripts/ci.sh":
		after = []string{"guarded file " + file + ": ambiguous change: foo: bar", gate.GuardNeedsGo}
	}
	return before, after
}

// see SCENARIOS QL-56
func TestQL56ProtectedKinds(t *testing.T) {
	const name = "QL-56 a workflow, .claude or secret file in the checkable part is owner-only/"
	files := []string{workflow, ".gitea/workflows/ci.yml", ".forgejo/workflows/ci.yml", ".claude/settings.json",
		"web/.claude/settings.json", "scripts/check-x.sh", "scripts/verify.sh", "scripts/ci.sh", "secrets/a",
		"deploy/tls.pem", "deploy/.env.prod", "deploy/my-secret.yaml"}
	for _, file := range files {
		t.Run(name+"owner_list/"+file, func(t *testing.T) {
			f := clearForge(openPR(), "x/\n[checkable]\n**\n", change{file, ambiguous})
			before, after := fixedReasons(file)
			wantOwnerOnly(t, f, clearTarget(""), slices.Concat(before, []string{ownerReason + file, gate.OwnerPathsNeedGo}, after)...)
		})
		t.Run(name+"guard_paths/"+file, func(t *testing.T) {
			tg := clearTarget("", "**")
			tg.OwnerPathsFile = ""
			before, _ := fixedReasons(file)
			wantOwnerOnly(t, clearForge(openPR(), "", change{file, ambiguous}), tg,
				append(before, "guarded file "+file+": ambiguous change: foo: bar", gate.GuardNeedsGo)...)
		})
	}
	t.Run(name+"tightened_beside_a_checkable_file", func(t *testing.T) {
		f := clearForge(openPR(), splitList, change{checkGo, plainEdit}, change{verifyScript, tightening})
		wantOwnerOnly(t, f, clearTarget("", verifyScript), ownerReason+checkGo, gate.OwnerPathsNeedGo)
	})
	t.Run(name+"a_tightened_one_alone_stays_green", func(t *testing.T) {
		f := clearForge(openPR(), splitList, change{verifyScript, tightening})
		if got := readClear(t, f, clearTarget("", verifyScript)); !got.Verdict.IsGreen() || !slices.Equal(f.refs, []string{base}) {
			t.Fatalf("Read = %+v, list read at %v; want green after one read at %s", got, f.refs, base)
		}
	})
}

// see SCENARIOS QL-56
func TestQL56Unreadable(t *testing.T) {
	t.Run("QL-56 an unreadable diff is an error although the head is cleared", func(t *testing.T) {
		f := clearForge(openPR(), splitList, change{checkGo, plainEdit})
		if got := readClear(t, f, clearTarget(headSHA)); !got.Verdict.IsGreen() {
			t.Fatalf("Read = %+v; want green while the diff is readable", got)
		}
		f.patchErr = forge.ErrNetwork
		_, err := gate.Read(context.Background(), f, clearTarget(headSHA))
		if !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("err = %v, want ErrUnreadable wrapping ErrNetwork", err)
		}
	})
}
