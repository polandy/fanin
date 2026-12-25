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
	movedFrom = "internal/gate/x.go"
	movedTo   = "internal/other/x.go"
)

// movedForge is a forge whose PR renames from to to; the file list names only the new path, as both forges do.
func movedForge(pr forge.PR, from, to string) *ownerPatchForge {
	ff := answer(pr)
	ff.files = []string{to}
	return &ownerPatchForge{fileForge: &fileForge{fakeForge: ff, contents: listing(fullList)},
		patches: []forge.FilePatch{{Path: to, From: from, ModeUnknown: true}}}
}

// TestQL49OwnerPathMovedAway: see SCENARIOS QL-49.
func TestQL49OwnerPathMovedAway(t *testing.T) {
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH: {openPR(), githubTarget()},
		forgeGT: {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
	}
	for name, fg := range forges {
		t.Run("QL-49_a_PR_that_renames_a_guarded_file_out_of_its_directory_is_RED_"+name, func(t *testing.T) {
			got, err := gate.Read(context.Background(), movedForge(fg.pr, movedFrom, movedTo), ownerTarget(fg.target))
			if err != nil {
				t.Fatal(err)
			}
			want := redAt(gate.CauseOwner, "changes owner paths: "+movedFrom, gate.OwnerPathsNeedGo)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("verdict (-want +got):\n%s", diff)
			}
		})
	}
}

// TestQL49RenameOutsideStaysGreen: see SCENARIOS QL-49.
func TestQL49RenameOutsideStaysGreen(t *testing.T) {
	t.Run("QL-49_a_rename_inside_the_unguarded_part_stays_green", func(t *testing.T) {
		f := movedForge(openPR(), "cmd/a.go", "cmd/b.go")
		tg := ownerTarget(githubTarget())
		tg.GuardPaths = []string{guardFile}
		got, err := gate.Read(context.Background(), f, tg)
		if err != nil || !got.Verdict.IsGreen() {
			t.Fatalf("Read = %+v, %v; want green", got, err)
		}
		if diff := cmp.Diff([]string{base}, f.refs); diff != "" {
			t.Errorf("list read at refs (-want +got):\n%s", diff)
		}
	})
}

// TestQL49GuardPathMovedAway: see SCENARIOS QL-49.
func TestQL49GuardPathMovedAway(t *testing.T) {
	for name, to := range map[string]string{"out_of_quality.guard_paths": "other/baseline.yaml", "to_a_new_name": guardFile + ".bak"} {
		t.Run("QL-49_a_file_moved_"+name+"_is_RED", func(t *testing.T) {
			tg := githubTarget()
			tg.GuardPaths = []string{guardFile}
			got, err := gate.Read(context.Background(), movedForge(openPR(), guardFile, to), tg)
			if err != nil {
				t.Fatal(err)
			}
			want := redAt(gate.CauseOwner, "guarded file "+guardFile+": moved away", gate.GuardNeedsGo)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("verdict (-want +got):\n%s", diff)
			}
		})
	}
}

// TestQL49OldPathsFailClosed: see SCENARIOS QL-49.
func TestQL49OldPathsFailClosed(t *testing.T) {
	guarded := githubTarget()
	guarded.GuardPaths = []string{guardFile}
	for name, tg := range map[string]gate.Target{"owner_list": ownerTarget(githubTarget()), "quality_guard": guarded} {
		t.Run("QL-49_a_failed_read_of_the_old_paths_is_an_error_not_green_"+name, func(t *testing.T) {
			f := movedForge(openPR(), movedFrom, movedTo)
			f.patchErr = forge.ErrNetwork
			_, err := gate.Read(context.Background(), f, tg)
			if !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, forge.ErrNetwork) {
				t.Fatalf("err = %v, want ErrUnreadable wrapping ErrNetwork", err)
			}
		})
		t.Run("QL-49_a_forge_that_cannot_read_diffs_is_an_error_"+name, func(t *testing.T) {
			ff := answer(openPR())
			ff.files = []string{movedTo}
			if _, err := gate.Read(context.Background(), ff, tg); !errors.Is(err, gate.ErrUnreadable) {
				t.Fatalf("err = %v, want ErrUnreadable", err)
			}
		})
	}
}

// Patches makes fileForge a forge with a diff that renames nothing.
func (f *fileForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) { return nil, nil }
