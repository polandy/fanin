package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const (
	fileBranch = "feat/file"
	fileHTML   = "a.html"
	fileSecond = "later body"
)

func fileRig(t *testing.T) *Store {
	t.Helper()
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task("t1")); err != nil {
			return err
		}
		for _, r := range []model.Run{
			{ID: "r1", TaskID: "t1", Number: 1, Branch: fileBranch, Token: "s1"},
			{ID: "r2", TaskID: "t1", Number: 2, Branch: fileBranch, Token: "s2"},
		} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	return s
}

func TestTaskFile(t *testing.T) {
	ctx := context.Background()
	report := func(t *testing.T, s *Store, run model.RunID, res model.Result) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunResult(ctx, run, res) })
	}

	t.Run("AF-1_a_file_report_stores_the_body_apart_from_the_run_result", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultFile, File: fileHTML, Content: "<p>one</p>"})
		f, err := s.TaskFile(ctx, "t1")
		if err != nil {
			t.Fatalf("TaskFile: %v", err)
		}
		if f.Name != fileHTML || f.Body != "<p>one</p>" || f.RunID != "r1" {
			t.Errorf("TaskFile = %+v, want a.html, the body and run r1", f)
		}
		runs, err := s.Runs(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if runs[0].Result == nil || runs[0].Result.Content != "" || runs[0].Result.File != fileHTML {
			t.Errorf("run result = %+v, want the name kept and no body", runs[0].Result)
		}
	})

	t.Run("AF-1_a_later_run_replaces_the_file", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultFile, File: fileHTML, Content: "one"})
		report(t, s, "r2", model.Result{Kind: model.ResultFile, File: "b.md", Content: fileSecond})
		f, err := s.TaskFile(ctx, "t1")
		if err != nil || f.Name != "b.md" || f.Body != fileSecond || f.RunID != "r2" {
			t.Errorf("TaskFile = %+v, %v; want run r2's b.md", f, err)
		}
	})

	t.Run("AF-3_a_file_report_without_a_body_stores_nothing", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultFile, File: fileHTML})
		if _, err := s.TaskFile(ctx, "t1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("TaskFile err = %v, want ErrNotFound", err)
		}
	})

	t.Run("AF-1_another_kind_stores_no_file", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultNothing, Text: "none"})
		if _, err := s.TaskFile(ctx, "t1"); !errors.Is(err, ErrNotFound) {
			t.Errorf("TaskFile err = %v, want ErrNotFound", err)
		}
	})
}
