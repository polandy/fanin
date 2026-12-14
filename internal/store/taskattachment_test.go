package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

const mockHTML = "mock.html"

func TestTaskAttachments(t *testing.T) {
	ctx := context.Background()
	png := []byte{0x89, 'P', 'N', 'G', 0, 0xff}
	report := func(t *testing.T, s *Store, run model.RunID, res model.Result) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunResult(ctx, run, res) })
	}

	t.Run("AF-5_a_pr_report_stores_its_files_apart_from_the_run_result", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultDonePR, PR: 7, Attachments: []model.Attachment{
			{Name: mockHTML, Data: []byte("<p>m</p>")}, {Name: "shot.png", Data: png}}})
		names, err := s.TaskAttachments(ctx, "t1")
		if err != nil || len(names) != 2 || names[0].Name != mockHTML || names[1].Name != "shot.png" {
			t.Fatalf("TaskAttachments = %+v, %v; want mock.html and shot.png", names, err)
		}
		f, err := s.TaskAttachment(ctx, "t1", "shot.png")
		if err != nil || string(f.Body) != string(png) || f.RunID != "r1" {
			t.Errorf("TaskAttachment = %+v, %v; want the png bytes of r1", f, err)
		}
	})

	t.Run("AF-5_a_later_run_replaces_a_file_of_the_same_name", func(t *testing.T) {
		s := fileRig(t)
		report(t, s, "r1", model.Result{Kind: model.ResultDonePR, PR: 7,
			Attachments: []model.Attachment{{Name: mockHTML, Data: []byte("one")}}})
		report(t, s, "r2", model.Result{Kind: model.ResultDonePR, PR: 7,
			Attachments: []model.Attachment{{Name: mockHTML, Data: []byte("two")}}})
		f, err := s.TaskAttachment(ctx, "t1", mockHTML)
		if err != nil || string(f.Body) != "two" || f.RunID != "r2" {
			t.Errorf("TaskAttachment = %+v, %v; want run r2's body", f, err)
		}
	})

	t.Run("AF-5_a_missing_file_is_ErrNotFound", func(t *testing.T) {
		s := fileRig(t)
		if _, err := s.TaskAttachment(ctx, "t1", "nope.html"); !errors.Is(err, ErrNotFound) {
			t.Errorf("TaskAttachment err = %v, want ErrNotFound", err)
		}
	})

	t.Run("AF-5_an_invalid_attachment_stores_nothing", func(t *testing.T) {
		s := fileRig(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 7,
				Attachments: []model.Attachment{{Name: "a.exe", Data: []byte("x")}}})
		})
		if !errors.Is(err, model.ErrInvalidResult) {
			t.Errorf("SetRunResult err = %v, want ErrInvalidResult", err)
		}
		if names, err := s.TaskAttachments(ctx, "t1"); err != nil || len(names) != 0 {
			t.Errorf("TaskAttachments = %+v, %v; want none", names, err)
		}
	})

	t.Run("AF-5_a_closed_store_is_an_error_not_an_empty_list", func(t *testing.T) {
		s := fileRig(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if names, err := s.TaskAttachments(ctx, "t1"); err == nil {
			t.Errorf("TaskAttachments = %+v, nil; want an error", names)
		}
		if _, err := s.TaskAttachment(ctx, "t1", mockHTML); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("TaskAttachment err = %v, want a read error, not ErrNotFound", err)
		}
	})
}
