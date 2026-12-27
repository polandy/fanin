package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// changeForge lists changed files through CompleteFiles on top of fakeForge.
type changeForge struct {
	*fakeForge
	changes []forge.FileChange
	err     error
}

func (f *changeForge) CompleteFiles(context.Context, string, int) ([]forge.FileChange, error) {
	return f.changes, f.err
}

func learnPRTarget() gate.Target {
	tg := githubTarget()
	tg.LearnPR = true
	return tg
}

func fileChange(status, path, from string) forge.FileChange {
	return forge.FileChange{Status: status, Path: path, From: from}
}

// see SCENARIOS LR-24
func TestLearnModifiesCode(t *testing.T) {
	red := []struct {
		name string
		c    []forge.FileChange
		want string
	}{
		{"LR-24_a_modified_script", []forge.FileChange{fileChange("modified", "scripts/run.sh", "")}, "scripts/run.sh"},
		{"LR-24_a_deleted_test", []forge.FileChange{fileChange("removed", "internal/a_test.go", "")}, "internal/a_test.go"},
		{"LR-24_a_renamed_script", []forge.FileChange{fileChange("renamed", "scripts/b.sh", "scripts/a.sh")}, "scripts/a.sh"},
		{"LR-24_a_script_renamed_to_md", []forge.FileChange{fileChange("renamed", "docs/a.md", "scripts/a.sh")}, "scripts/a.sh"},
		{"LR-24_an_unknown_status_is_not_an_add", []forge.FileChange{fileChange("changed", "x.go", "")}, "x.go"},
	}
	for _, tc := range red {
		t.Run(tc.name, func(t *testing.T) {
			f := &changeForge{fakeForge: answer(openPR()), changes: tc.c}
			res, err := gate.Read(context.Background(), f, learnPRTarget())
			if err != nil || res.Verdict != gate.Red || res.Cause != gate.CauseLearnModifiesCode || res.Head != headSHA {
				t.Fatalf("Read = %+v, %v; want RED %s", res, err, gate.CauseLearnModifiesCode)
			}
			if !strings.Contains(strings.Join(res.Reasons, "\n"), tc.want) {
				t.Errorf("reasons = %q, want the file %q named", res.Reasons, tc.want)
			}
		})
	}
	t.Run("LR-24_added_files_and_edited_markdown_pass", func(t *testing.T) {
		f := &changeForge{fakeForge: answer(openPR()), changes: []forge.FileChange{
			fileChange("added", "internal/new_test.go", ""), fileChange("added", "scripts/lint/x.sh", ""),
			fileChange("modified", "CLAUDE.md", ""), fileChange("renamed", "docs/b.md", "docs/a.md")}}
		res, err := gate.Read(context.Background(), f, learnPRTarget())
		if err != nil || res.Verdict != gate.Green {
			t.Errorf("Read = %+v, %v; want GREEN", res, err)
		}
	})
	t.Run("LR-24_a_PR_without_the_label_is_not_checked", func(t *testing.T) {
		f := &changeForge{fakeForge: answer(openPR()), changes: []forge.FileChange{fileChange("modified", "a.sh", "")}}
		res, err := gate.Read(context.Background(), f, githubTarget())
		if err != nil || res.Verdict != gate.Green {
			t.Errorf("Read = %+v, %v; want GREEN", res, err)
		}
	})
	t.Run("LR-24_an_unreadable_file_list_is_an_error", func(t *testing.T) {
		f := &changeForge{fakeForge: answer(openPR()), err: errBroken}
		if _, err := gate.Read(context.Background(), f, learnPRTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("LR-24_a_forge_without_the_list_is_an_error", func(t *testing.T) {
		if _, err := gate.Read(context.Background(), answer(openPR()), learnPRTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("LR-24_a_curate_PR_without_row_is_checked_by_label", func(t *testing.T) {
		tg := learnPRTarget()
		tg.Learned = ""
		f := &changeForge{fakeForge: answer(openPR()), changes: []forge.FileChange{fileChange("modified", "a.sh", "")}}
		if res, err := gate.Read(context.Background(), f, tg); err != nil || res.Cause != gate.CauseLearnModifiesCode {
			t.Errorf("Read = %+v, %v; want RED", res, err)
		}
	})
}
