package intake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/storetest"
)

var errLsFiles = errors.New("git ls-files failed")

// The paths and the project of the dry run and repo tree tests.
const (
	projNope   = "nope"
	fileReadme = "README.md"
	fileWebApp = "internal/api/web/app.js"
	dirDocUser = "docs/user/"
)

// see SCENARIOS IN-24: the dry run answers what Queue would store and queues nothing.
func TestCheckIN24(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-24_findings_without_a_task", func(t *testing.T) {
		svc, st := thinService(t, false)
		got, err := svc.Check(ctx, thinReq("short"))
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		want := []string{WarnNoScope, WarnShortText, WarnNoTests, WarnNoDocs, WarnNoModel}
		if diff := cmp.Diff(want, thinCodes(got.Warnings)); diff != "" || got.Strict {
			t.Errorf("codes (-want +got):\n%s strict=%v", diff, got.Strict)
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; a dry run queues nothing", ts)
		}
	})
	t.Run("IN-24_a_complete_task_has_no_finding", func(t *testing.T) {
		svc, _ := thinService(t, false)
		got, err := svc.Check(ctx, thinReq(fullText, "internal/fetch/"))
		if err != nil || len(got.Warnings) != 0 {
			t.Fatalf("Check = %+v, %v; want no finding", got, err)
		}
	})
	t.Run("IN-24_strict_answers_the_findings_as_strict", func(t *testing.T) {
		svc, st := thinService(t, true)
		got, err := svc.Check(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Check: %v; strict findings are an answer, not an error", err)
		}
		if diff := cmp.Diff([]string{WarnNoScope}, thinCodes(got.Warnings)); diff != "" || !got.Strict {
			t.Errorf("codes (-want +got):\n%s strict=%v", diff, got.Strict)
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
	})
	t.Run("IN-24_a_bad_scope_path_is_refused", func(t *testing.T) {
		svc, _ := thinService(t, false)
		_, err := svc.Check(ctx, thinReq(fullText, "../secrets/key"))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "..") {
			t.Fatalf("Check = %v; want ErrInvalid naming the .. segment", err)
		}
	})
	t.Run("IN-24_an_unknown_project_is_refused", func(t *testing.T) {
		svc, _ := thinService(t, false)
		_, err := svc.Check(ctx, TaskRequest{Project: projNope, Task: "x", Check: true})
		if !errors.Is(err, ErrUnknownProject) {
			t.Fatalf("Check = %v; want ErrUnknownProject", err)
		}
	})
	t.Run("IN-24_the_lane_is_derived", func(t *testing.T) {
		svc := lanesService(t)
		got, err := svc.Check(ctx, TaskRequest{Project: projGH, Task: "a", AllowedPaths: []string{fileWebApp},
			Check: true})
		if err != nil || got.Lane != "ui" {
			t.Fatalf("Check = %+v, %v; want lane ui", got, err)
		}
	})
	t.Run("IN-24_the_owners_lane_wins", func(t *testing.T) {
		got, err := lanesService(t).Check(ctx, TaskRequest{Project: projGH, Task: "a", Lane: laneBackend,
			AllowedPaths: []string{fileWebApp}, Check: true})
		if err != nil || got.Lane != laneBackend {
			t.Fatalf("Check = %+v, %v; want lane %s", got, err, laneBackend)
		}
	})
	t.Run("IN-24_the_default_scope_is_a_notice", func(t *testing.T) {
		svc := defaultScopeService(t, false, "docs/")
		got, err := svc.Check(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if diff := cmp.Diff([]string{WarnDefaultScope}, thinCodes(got.Warnings)); diff != "" {
			t.Errorf("codes (-want +got):\n%s", diff)
		}
	})
	t.Run("IN-24_a_bad_bracket_is_refused", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Host = config.HostLocal
		svc := New(cfg, storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))).
			WithTracked(func(context.Context, config.Project) ([]string, error) { return []string{fileReadme}, nil })
		_, err := svc.Check(ctx, thinReq(fullText, "src/[id]/x"))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Check = %v; want ErrInvalid", err)
		}
	})
}

func treeService(t *testing.T, host string, files []string, err error) *Service {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].Host = host
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	return New(cfg, st).WithTracked(func(context.Context, config.Project) ([]string, error) { return files, err })
}

// see SCENARIOS IN-25: the repo tree of a local project, one directory at a time.
func TestPathsIN25(t *testing.T) {
	ctx := context.Background()
	files := []string{fileReadme, "docs/user/a.md", "docs/dev/b.md", fileWebApp,
		"internal/api/web/style.css", "internal/api/wire/x.go", "internal/api/waiting.go", "internal/gate/g.go"}
	for _, tc := range []struct {
		name, prefix string
		want         []PathEntry
	}{
		{"root", "", []PathEntry{{Path: "docs/", Dir: true, Files: 2}, {Path: "internal/", Dir: true, Files: 5},
			{Path: fileReadme}}},
		{"a_typed_rest_narrows_the_directory", "internal/api/w", []PathEntry{
			{Path: "internal/api/web/", Dir: true, Files: 2}, {Path: "internal/api/wire/", Dir: true, Files: 1},
			{Path: "internal/api/waiting.go"}}},
		{"a_folder_lists_its_children", "docs/", []PathEntry{{Path: "docs/dev/", Dir: true, Files: 1},
			{Path: dirDocUser, Dir: true, Files: 1}}},
		{"no_match_is_empty", "nope/", nil},
	} {
		t.Run("IN-25_"+tc.name, func(t *testing.T) {
			got, err := treeService(t, config.HostLocal, files, nil).Paths(ctx, projGH, tc.prefix)
			if err != nil {
				t.Fatalf("Paths: %v", err)
			}
			if diff := cmp.Diff(tc.want, got.Entries); diff != "" || got.Truncated {
				t.Errorf("entries (-want +got):\n%s truncated=%v", diff, got.Truncated)
			}
		})
	}
	t.Run("IN-25_a_long_directory_is_cut", func(t *testing.T) {
		var many []string
		for i := range MaxPathEntries + 5 {
			many = append(many, fmt.Sprintf("f%03d.go", i))
		}
		got, err := treeService(t, config.HostLocal, many, nil).Paths(ctx, projGH, "")
		if err != nil || len(got.Entries) != MaxPathEntries || !got.Truncated {
			t.Fatalf("Paths = %d entries, truncated %v, %v; want %d and truncated", len(got.Entries), got.Truncated, err,
				MaxPathEntries)
		}
	})
	t.Run("IN-25_a_remote_project_has_no_tree", func(t *testing.T) {
		_, err := treeService(t, "nuc", files, nil).Paths(ctx, projGH, "")
		if !errors.Is(err, ErrNoTree) || !strings.Contains(err.Error(), "nuc") {
			t.Fatalf("Paths = %v; want ErrNoTree naming the host", err)
		}
	})
	t.Run("IN-25_without_a_lister_there_is_no_tree", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Host = config.HostLocal
		_, err := New(cfg, storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))).
			Paths(ctx, projGH, "")
		if !errors.Is(err, ErrNoTree) {
			t.Fatalf("Paths = %v; want ErrNoTree", err)
		}
	})
	t.Run("IN-25_an_unknown_project_is_refused", func(t *testing.T) {
		_, err := treeService(t, config.HostLocal, files, nil).Paths(ctx, projNope, "")
		if !errors.Is(err, ErrUnknownProject) {
			t.Fatalf("Paths = %v; want ErrUnknownProject", err)
		}
	})
	t.Run("IN-25_a_failed_listing_is_an_error", func(t *testing.T) {
		_, err := treeService(t, config.HostLocal, nil, errLsFiles).Paths(ctx, projGH, "")
		if !errors.Is(err, errLsFiles) || errors.Is(err, ErrNoTree) {
			t.Fatalf("Paths = %v; want the lister's error", err)
		}
	})
}
