package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// caseUnknownProject names the unknown project case of the dry run and tree tests.
const caseUnknownProject = "unknown_project"

// see SCENARIOS IN-24: POST /api/v1/tasks/check answers the dry run and maps its refusals like POST /api/v1/tasks.
func TestPostTasksCheckIN24(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-24_the_findings_lane_and_strict", func(t *testing.T) {
		in := &fakeIntake{checked: intake.Checked{Lane: "ui", Strict: true,
			Warnings: []model.IntakeWarning{{Code: intake.WarnNoDocs, Message: "no docs"}}}}
		_, c := startTaskAPI(t, in)
		got, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", AllowedPaths: []string{"a/"},
			After: []string{"t0@verified"}, Lane: "ui", Model: "opus"})
		if err != nil {
			t.Fatalf("CheckTask: %v", err)
		}
		want := wire.TaskCheck{Lane: "ui", Strict: true,
			Warnings: []wire.IntakeWarning{{Code: intake.WarnNoDocs, Message: "no docs"}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		if len(in.checks) != 1 || !in.checks[0].Check || in.checks[0].Model != "opus" ||
			in.checks[0].After[0] != "t0" || len(in.checks[0].AfterVerified) != 1 || in.checks[0].Lane != "ui" {
			t.Errorf("intake saw %+v; want the request with Check set", in.checks)
		}
		if len(in.got) != 0 {
			t.Errorf("Enqueue ran %d times; a check queues nothing", len(in.got))
		}
	})
	t.Run("IN-31_the_weak_kind_and_whether_the_add_queues", func(t *testing.T) {
		notice := []model.IntakeWarning{{Code: intake.WarnRerouted, Message: "queued on claude"},
			{Code: intake.WarnTooWide, Message: "wide"}}
		for _, tc := range []struct {
			checked intake.Checked
			weak    string
			queues  bool
		}{
			{intake.Checked{Strict: true, Weak: hostLocal, Warnings: notice[1:]}, hostLocal, false},
			{intake.Checked{Strict: true, Warnings: notice}, "", true},
		} {
			_, c := startTaskAPI(t, &fakeIntake{checked: tc.checked})
			got, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x"})
			if err != nil || got.WeakKind != tc.weak || got.Queues != tc.queues {
				t.Errorf("CheckTask = %+v, %v; want weak_kind %q, queues %v", got, err, tc.weak, tc.queues)
			}
		}
	})
	t.Run("IN-24_no_finding_is_an_empty_list", func(t *testing.T) {
		_, c := startTaskAPI(t, &fakeIntake{})
		got, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x"})
		if err != nil || got.Warnings == nil || len(got.Warnings) != 0 {
			t.Fatalf("CheckTask = %+v, %v; want warnings []", got, err)
		}
	})
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"invalid_scope_path", fmt.Errorf("%w: allowed_paths: bad", intake.ErrInvalid), http.StatusBadRequest},
		{caseUnknownProject, intake.ErrUnknownProject, http.StatusNotFound},
		{"store_error", errRefused, http.StatusInternalServerError},
	} {
		t.Run("IN-24_"+tc.name, func(t *testing.T) {
			_, c := startTaskAPI(t, &fakeIntake{err: tc.err})
			_, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", AllowedPaths: []string{"../x"}})
			var ce *client.Error
			if !errors.As(err, &ce) || ce.Status != tc.status {
				t.Fatalf("CheckTask = %v; want %d", err, tc.status)
			}
		})
	}
	t.Run("IN-24_a_bad_after_level_is_400", func(t *testing.T) {
		_, c := startTaskAPI(t, &fakeIntake{})
		_, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"t0@soon"}})
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusBadRequest {
			t.Fatalf("CheckTask = %v; want 400", err)
		}
	})
	t.Run("IN-24_without_intake_500", func(t *testing.T) {
		_, c := startTaskAPI(t, nil)
		_, err := c.CheckTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x"})
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusInternalServerError {
			t.Fatalf("CheckTask = %v; want 500", err)
		}
	})
}

// see SCENARIOS IN-25: GET /api/v1/projects/{p}/paths lists one directory of the repo tree.
func TestGetProjectPathsIN25(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-25_the_entries", func(t *testing.T) {
		in := &fakeIntake{paths: intake.PathList{Truncated: true, Entries: []intake.PathEntry{
			{Path: "internal/api/web/", Dir: true, Files: 2}, {Path: "internal/api/waiting.go"}}}}
		_, c := startTaskAPI(t, in)
		got, err := c.ProjectPaths(ctx, projAlpha, "internal/api/w")
		if err != nil {
			t.Fatalf("ProjectPaths: %v", err)
		}
		want := wire.PathList{Prefix: "internal/api/w", Truncated: true, Entries: []wire.PathEntry{
			{Path: "internal/api/web/", Dir: true, Files: 2}, {Path: "internal/api/waiting.go"}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{projAlpha + " internal/api/w"}, in.listed); diff != "" {
			t.Errorf("intake saw (-want +got):\n%s", diff)
		}
	})
	t.Run("IN-25_an_empty_directory_is_an_empty_list", func(t *testing.T) {
		_, c := startTaskAPI(t, &fakeIntake{})
		got, err := c.ProjectPaths(ctx, projAlpha, "")
		if err != nil || got.Entries == nil {
			t.Fatalf("ProjectPaths = %+v, %v; want entries []", got, err)
		}
	})
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"no_tree", fmt.Errorf("%w: project alpha runs on host nuc", intake.ErrNoTree), http.StatusConflict},
		{caseUnknownProject, intake.ErrUnknownProject, http.StatusNotFound},
		{"lister_error", errRefused, http.StatusInternalServerError},
	} {
		t.Run("IN-25_"+tc.name, func(t *testing.T) {
			_, c := startTaskAPI(t, &fakeIntake{err: tc.err})
			_, err := c.ProjectPaths(ctx, projAlpha, "")
			var ce *client.Error
			if !errors.As(err, &ce) || ce.Status != tc.status {
				t.Fatalf("ProjectPaths = %v; want %d", err, tc.status)
			}
		})
	}
	t.Run("IN-25_without_intake_500", func(t *testing.T) {
		_, c := startTaskAPI(t, nil)
		_, err := c.ProjectPaths(ctx, projAlpha, "")
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusInternalServerError {
			t.Fatalf("ProjectPaths = %v; want 500", err)
		}
	})
}
