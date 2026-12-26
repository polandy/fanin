package intake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const thinMin = 100

// fullText passes every thin-task check at thinMin characters.
var fullText = "Add the retry to the fetcher so a timeout is tried again before it fails the task.\n" +
	"Tests: a table test for the timeout and the final failure.\n" +
	"Docs: update docs/dev/spec/fetch.md and docs/user/operation.md.\n" +
	"Recommended model: sonnet (small and bounded)."

func thinService(t *testing.T, strict bool) (*Service, *store.Store) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	cfg := testConfig()
	cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin, Strict: strict}
	return New(cfg, st), st
}

func thinCodes(ws []model.IntakeWarning) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Code)
	}
	return out
}

// acceptReq is thinReq with the findings accepted, so the task queues with them.
func acceptReq(text string, paths ...string) TaskRequest {
	r := thinReq(text, paths...)
	r.AcceptWarnings = true
	return r
}

func thinReq(text string, paths ...string) TaskRequest {
	return TaskRequest{Project: projGH, Task: text, AllowedPaths: paths, Check: true}
}

func TestThinTaskIN14(t *testing.T) {
	if len(fullText) < thinMin {
		t.Fatalf("fullText has %d characters; the fixture needs %d", len(fullText), thinMin)
	}
	t.Run("IN-14_a_complete_task_has_no_warning", func(t *testing.T) {
		svc, st := thinService(t, false)
		got, err := svc.Enqueue(context.Background(), thinReq(fullText, "internal/fetch/"))
		if err != nil || len(got.Warnings) != 0 {
			t.Fatalf("Enqueue = %+v, %v; want no warning", got.Warnings, err)
		}
		if ts := openTasks(t, st); len(ts) != 1 {
			t.Errorf("tasks = %v; want one", ts)
		}
	})
	for _, tc := range []struct {
		name  string
		text  string
		paths []string
		code  string
	}{
		{"no_allowed_paths", fullText, nil, WarnNoScope},
		{"short_text", "Tests: x.\nDocs: y.\nRecommended model: sonnet", []string{"a/"}, WarnShortText},
		{"no_tests", strings.ReplaceAll(fullText, "Tests: a table test for the timeout and the final failure.", "Cover the timeout and the final failure."), []string{"a/"}, WarnNoTests},
		{"no_docs", strings.ReplaceAll(fullText, "Docs: update docs/dev/spec/fetch.md and docs/user/operation.md.", "Keep the change small and bounded."), []string{"a/"}, WarnNoDocs},
		{"no_model", strings.ReplaceAll(fullText, "Recommended model: sonnet (small and bounded).", "Keep the change small and bounded."), []string{"a/"}, WarnNoModel},
	} {
		t.Run("IN-14_"+tc.name+"_alone", func(t *testing.T) {
			svc, st := thinService(t, false)
			got, err := svc.Enqueue(context.Background(), acceptReq(tc.text, tc.paths...))
			if err != nil {
				t.Fatalf("Enqueue: %v; a finding warns and still queues", err)
			}
			if diff := cmp.Diff([]string{tc.code}, thinCodes(got.Warnings)); diff != "" {
				t.Errorf("warning codes (-want +got):\n%s", diff)
			}
			if got.Warnings[0].Message == "" {
				t.Errorf("warning %+v has no message; it names the fix", got.Warnings[0])
			}
			stored, err := st.Task(context.Background(), got.ID)
			if err != nil || cmp.Diff(got.Warnings, stored.Warnings) != "" {
				t.Errorf("stored warnings = %+v, %v; want %+v", stored.Warnings, err, got.Warnings)
			}
		})
	}
	t.Run("IN-14_a_source_without_the_check_gets_no_warning", func(t *testing.T) {
		svc, _ := thinService(t, true)
		r := thinReq("fix it")
		r.Check = false
		if got, err := svc.Enqueue(context.Background(), r); err != nil || len(got.Warnings) != 0 {
			t.Errorf("Enqueue = %+v, %v; want it queued without warnings", got.Warnings, err)
		}
	})
	t.Run("IN-14_an_analysis_is_not_checked", func(t *testing.T) {
		svc, _ := thinService(t, true)
		got, err := svc.Enqueue(context.Background(), TaskRequest{Project: projGH, Analyze: "why?", Check: true})
		if err != nil || len(got.Warnings) != 0 {
			t.Errorf("Enqueue = %+v, %v; want an analysis queued without warnings", got.Warnings, err)
		}
	})
	t.Run("IN-14_min_text_chars_zero_turns_the_length_check_off", func(t *testing.T) {
		svc, _ := thinService(t, false)
		svc.cfg = func() config.Config {
			c := testConfig()
			c.Projects[0].Intake = config.Intake{}
			return c
		}()
		got, err := svc.Enqueue(context.Background(), thinReq("Tests: x. Docs: y. Recommended model: sonnet", "a/"))
		if err != nil || len(got.Warnings) != 0 {
			t.Errorf("Enqueue = %+v, %v; want no warning", got.Warnings, err)
		}
	})
}

func TestThinTaskStrictIN15(t *testing.T) {
	t.Run("IN-15_strict_refuses_with_the_list_and_queues_nothing", func(t *testing.T) {
		svc, st := thinService(t, true)
		_, err := svc.Enqueue(context.Background(), thinReq("fix it"))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Enqueue err = %v; want ErrInvalid", err)
		}
		for _, code := range []string{WarnNoScope, WarnShortText, WarnNoTests, WarnNoDocs, WarnNoModel} {
			if !strings.Contains(err.Error(), code) {
				t.Errorf("error %q does not name %s", err, code)
			}
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
	})
	t.Run("IN-15_strict_queues_a_complete_task", func(t *testing.T) {
		svc, _ := thinService(t, true)
		if _, err := svc.Enqueue(context.Background(), thinReq(fullText, "internal/fetch/")); err != nil {
			t.Errorf("Enqueue: %v", err)
		}
	})
	t.Run("IN-15_not_strict_queues_with_every_warning", func(t *testing.T) {
		svc, st := thinService(t, false)
		got, err := svc.Enqueue(context.Background(), acceptReq("fix it"))
		if err != nil || len(got.Warnings) != 5 {
			t.Fatalf("Enqueue = %+v, %v; want five warnings", got.Warnings, err)
		}
		if ts := openTasks(t, st); len(ts) != 1 {
			t.Errorf("tasks = %v; want one", ts)
		}
	})
}

func TestThinTaskFixLaneIN17(t *testing.T) {
	t.Run("IN-17_a_fix_lane_task_follows_the_same_rules", func(t *testing.T) {
		svc, _ := thinService(t, false)
		ctx := context.Background()
		target, err := svc.Enqueue(ctx, thinReq(fullText, "a/"))
		if err != nil {
			t.Fatalf("Enqueue target: %v", err)
		}
		r := acceptReq("fix main", "a/")
		r.FixFor = string(target.ID)
		fix, err := svc.Enqueue(ctx, r)
		if err != nil || !fix.FixLane {
			t.Fatalf("Enqueue fix = %+v, %v; want a fix lane task", fix, err)
		}
		want := []string{WarnShortText, WarnNoTests, WarnNoDocs, WarnNoModel}
		if diff := cmp.Diff(want, thinCodes(fix.Warnings)); diff != "" {
			t.Errorf("warning codes (-want +got):\n%s", diff)
		}
	})
	t.Run("IN-17_strict_refuses_a_thin_fix_lane_task", func(t *testing.T) {
		svc, st := thinService(t, true)
		r := thinReq("fix main", "a/")
		r.FixFor = "alpha-1"
		if _, err := svc.Enqueue(context.Background(), r); !errors.Is(err, ErrInvalid) {
			t.Errorf("Enqueue err = %v; want ErrInvalid", err)
		}
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
	})
}
