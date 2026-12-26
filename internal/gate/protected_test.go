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
	verifyScript    = "scripts/verify.sh"
	lintConfig      = ".golangci.yml"
	agentConfig     = ".claude/settings.json"
	secretFile      = "secrets/prod.yaml"
	featureMap      = ".claude/skills/verify-widget/features/login.md"
	neutralEdit     = "-# old note\n+# new note\n"
	giteaFlow       = ".gitea/workflows/ci.yml"
	exceptionReason = "exception added: go vet ./... || true"
	forgejoFlow     = ".forgejo/workflows/ci.yml"
	checkScript     = "scripts/check-x.sh"
	tightKind       = "tightening"
	baselineUp      = "-max: 10\n+max: 12\n"
	stepRemoved     = "-\tgo vet ./...\n"
	exceptionAdded  = "+go vet ./... || true\n"
	protected       = "changes protected files: "
)

// see SCENARIOS QL-60
func TestQL60OwnerFilesNeedGo(t *testing.T) {
	giteaPR := openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, ""))
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{forgeGH: {openPR(), githubTarget()}, forgeGT: {giteaPR, giteaTarget()}}
	for name, fg := range forges {
		for _, file := range []string{workflow, giteaFlow, forgejoFlow, secretFile} {
			for kind, body := range map[string]string{"loosening": "-      - run: make test\n",
				"neutral": neutralEdit, tightKind: "+      - run: make vuln\n"} {
				t.Run("QL-60 a "+kind+" change without any project setting is RED/"+name+"/"+file, func(t *testing.T) {
					got := readClear(t, clearForge(fg.pr, "", change{file, body}), fg.target)
					wantResult(t, redAt(gate.CauseOwner, protected+file, gate.ProtectedNeedGo), got)
				})
			}
			t.Run("QL-60 a rename away counts by the old name/"+name+"/"+file, func(t *testing.T) {
				got := readClear(t, movedForge(fg.pr, file, "docs/old.txt"), fg.target)
				wantResult(t, redAt(gate.CauseOwner, protected+file, gate.ProtectedNeedGo), got)
			})
			t.Run("QL-60 a rename to it counts by the new name/"+name+"/"+file, func(t *testing.T) {
				got := readClear(t, movedForge(fg.pr, "docs/old.txt", file), fg.target)
				wantResult(t, redAt(gate.CauseOwner, protected+file, gate.ProtectedNeedGo), got)
			})
		}
	}
	t.Run("QL-60 a file only the diff names counts too", func(t *testing.T) {
		f := clearForge(openPR(), "", change{mainGo, plainEdit})
		f.patches = append(f.patches, onePatch(workflow, plainEdit)...)
		wantResult(t, redAt(gate.CauseOwner, protected+workflow, gate.ProtectedNeedGo), readClear(t, f, githubTarget()))
	})
	t.Run("QL-60 a cleared head does not release it", func(t *testing.T) {
		tg := githubTarget()
		tg.GuardCleared = headSHA
		got := readClear(t, clearForge(openPR(), "", change{workflow, neutralEdit}, change{makefile, ambiguous}), tg)
		if got.Verdict != gate.Red || got.Checkable {
			t.Errorf("Read = %+v; want RED, the owner's alone", got)
		}
	})
	t.Run("QL-60 the owner's go releases it", func(t *testing.T) {
		tg := githubTarget()
		tg.GuardGo = true
		if got := readClear(t, clearForge(openPR(), "", change{workflow, neutralEdit}), tg); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
}

// see SCENARIOS QL-61
func TestQL61LooseningNeedsGo(t *testing.T) {
	tests := map[string]struct{ loose, reason string }{
		makefile:              {stepRemoved, "check step removed: go vet ./..."},
		lintConfig:            {baselineUp, "baseline up: max: 12"},
		verifyScript:          {exceptionAdded, exceptionReason},
		"scripts/ci-lint.sh":  {exceptionAdded, exceptionReason},
		checkScript:           {exceptionAdded, exceptionReason},
		".claude/hooks/x.yml": {"+enabled: false\n", "rule disabled: enabled: false"},
	}
	for file, tc := range tests {
		guarded := "guarded file " + file + ": "
		t.Run("QL-61 a loosening without quality.guard_paths is RED/"+file, func(t *testing.T) {
			got := readClear(t, clearForge(openPR(), "", change{file, tc.loose}), githubTarget())
			wantResult(t, redAt(gate.CauseOwner, guarded+tc.reason, gate.GuardNeedsGo), got)
		})
		t.Run("QL-61 a project's own guard_paths do not replace the fixed list/"+file, func(t *testing.T) {
			tg := githubTarget()
			tg.GuardPaths = []string{guardFile}
			got := readClear(t, clearForge(openPR(), "", change{file, tc.loose}), tg)
			wantResult(t, redAt(gate.CauseOwner, guarded+tc.reason, gate.GuardNeedsGo), got)
		})
		for kind, body := range map[string]string{"neutral": neutralEdit, tightKind: tightening} {
			t.Run("QL-61 a "+kind+" change stays green/"+file, func(t *testing.T) {
				if got := readClear(t, clearForge(openPR(), "", change{file, body}), githubTarget()); !got.Verdict.IsGreen() {
					t.Errorf("Read = %+v; want green", got)
				}
			})
		}
		t.Run("QL-61 a rename away is RED by the old name/"+file, func(t *testing.T) {
			got := readClear(t, movedForge(openPR(), file, "docs/old.txt"), githubTarget())
			wantResult(t, redAt(gate.CauseOwner, guarded+"moved away", gate.GuardNeedsGo), got)
		})
		t.Run("QL-61 a pure rename to it is RED/"+file, func(t *testing.T) {
			got := readClear(t, movedForge(openPR(), "docs/old.txt", file), githubTarget())
			wantResult(t, redAt(gate.CauseOwner, guarded+"ambiguous change: no diff available", gate.GuardNeedsGo), got)
		})
	}
}

// see SCENARIOS QL-61
func TestQL61HiddenContent(t *testing.T) {
	guarded := "guarded file " + makefile + ": ambiguous change: "
	t.Run("QL-61 a rename to it with a neutral edit is RED, the diff hides the rest", func(t *testing.T) {
		f := movedForge(openPR(), "docs/old.txt", makefile)
		f.patches[0].Patch = "@@ -1 +1 @@\n" + neutralEdit
		if got := readClear(t, f, githubTarget()); got.Reasons[0] != guarded+"moved here from docs/old.txt" {
			t.Errorf("Read = %+v; want RED naming the old path", got)
		}
	})
	t.Run("QL-61 a symlink in its place is RED whatever its target", func(t *testing.T) {
		f := clearForge(openPR(), "", change{makefile, "+#evil\n"})
		f.patches[0].Irregular = true
		if got := readClear(t, f, githubTarget()); got.Reasons[0] != guarded+"the file is or was no regular file" {
			t.Errorf("Read = %+v; want RED", got)
		}
	})
}

// see SCENARIOS QL-61
func TestQL61FeatureMaps(t *testing.T) {
	edit := change{featureMap, "+Open the login page.\n"}
	t.Run("QL-61 a feature map is no agent file", func(t *testing.T) {
		if got := readClear(t, clearForge(openPR(), "", edit), githubTarget()); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
	t.Run("QL-61 a renamed feature map stays green", func(t *testing.T) {
		f := movedForge(openPR(), featureMap, ".claude/skills/verify-widget/features/sign-in.md")
		if got := readClear(t, f, githubTarget()); !got.Verdict.IsGreen() {
			t.Errorf("Read = %+v; want green", got)
		}
	})
	t.Run("QL-61 the project's guard_paths still hold a feature map", func(t *testing.T) {
		tg := githubTarget()
		tg.GuardPaths = []string{".claude/"}
		if got := readClear(t, clearForge(openPR(), "", edit), tg); got.Cause != gate.CauseOwner {
			t.Errorf("Read = %+v; want RED for the owner", got)
		}
	})
	t.Run("QL-61 an agent file moved onto a feature map path is moved away", func(t *testing.T) {
		got := readClear(t, movedForge(openPR(), agentConfig, featureMap), githubTarget())
		wantResult(t, redAt(gate.CauseOwner, "guarded file "+agentConfig+": moved away", gate.GuardNeedsGo), got)
	})
}

// see SCENARIOS QL-62
func TestQL62Unreadable(t *testing.T) {
	t.Run("QL-62 a diff that cannot be read is an error", func(t *testing.T) {
		f := clearForge(openPR(), "", change{mainGo, plainEdit})
		f.patchErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), f, githubTarget()); !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrUnreadable wrapping ErrNetwork", err)
		}
	})
	t.Run("QL-62 a file list that cannot be read is an error", func(t *testing.T) {
		f := clearForge(openPR(), "", change{mainGo, plainEdit})
		f.filesErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), f, githubTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("QL-62 a forge that cannot read diffs is an error", func(t *testing.T) {
		if _, err := gate.Read(context.Background(), noDiffs{answer(openPR())}, githubTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("QL-62 a protected file missing from the diff is an error", func(t *testing.T) {
		f := clearForge(openPR(), "", change{makefile, neutralEdit})
		f.patches = onePatch(mainGo, plainEdit)
		if _, err := gate.Read(context.Background(), f, githubTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("QL-62 a file without hunks is RED", func(t *testing.T) {
		f := clearForge(openPR(), "", change{makefile, ""})
		f.patches[0].Patch = ""
		got := readClear(t, f, githubTarget())
		wantResult(t, redAt(gate.CauseOwner, "guarded file "+makefile+": ambiguous change: no diff available", gate.GuardNeedsGo), got)
	})
}

// see SCENARIOS QL-63
func TestQL63NeedsGo(t *testing.T) {
	patches := func(cs ...change) []forge.FilePatch { return clearForge(openPR(), "", cs...).patches }
	tests := map[string]struct {
		patches []forge.FilePatch
		want    []string
	}{
		"QL-63 it names each file the gate would hold, once": {
			patches(change{workflow, neutralEdit}, change{makefile, ambiguous + "+baz: qux\n"}, change{lintConfig, tightening},
				change{ownerList, plainEdit}, change{mainGo, plainEdit}), []string{workflow, ownerList, makefile}},
		"QL-63 a file moved away is named by its old path": {
			[]forge.FilePatch{{Path: "docs/x", From: verifyScript, ModeUnknown: true}}, []string{verifyScript}},
		"QL-63 nothing to say": {patches(change{mainGo, plainEdit}, change{makefile, neutralEdit}), nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := gate.ProtectedNeedingGo(tc.patches, ownerList)
			wantFiles(t, tc.want, got)
		})
	}
}

func wantFiles(t *testing.T, want, got []string) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("files (-want +got):\n%s", diff)
	}
}
