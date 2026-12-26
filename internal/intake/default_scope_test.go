package intake

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
)

func defaultScopeService(t *testing.T, strict bool, def ...string) *Service {
	t.Helper()
	svc, _ := thinService(t, strict)
	cfg := testConfig()
	cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin, Strict: strict}
	cfg.Projects[0].DefaultAllowedPaths = def
	svc.cfg = cfg
	return svc
}

func TestDefaultAllowedPathsIN22(t *testing.T) {
	ctx := context.Background()
	def := []string{"internal/fetch/", "docs/user/"}
	t.Run("IN-22_a_task_without_allow_gets_the_default_and_says_so", func(t *testing.T) {
		svc := defaultScopeService(t, false, def...)
		got, err := svc.Enqueue(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		if diff := cmp.Diff(def, got.AllowedPaths); diff != "" {
			t.Errorf("AllowedPaths (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{WarnDefaultScope}, thinCodes(got.Warnings)); diff != "" {
			t.Errorf("notice codes (-want +got):\n%s", diff)
		}
		if m := got.Warnings[0].Message; m == "" {
			t.Errorf("notice %+v has no message", got.Warnings[0])
		}
	})
	t.Run("IN-22_the_default_is_a_copy_of_the_config", func(t *testing.T) {
		svc := defaultScopeService(t, false, def...)
		got, err := svc.Enqueue(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		got.AllowedPaths[0] = "changed/"
		if diff := cmp.Diff([]string{"internal/fetch/", "docs/user/"}, def); diff != "" {
			t.Errorf("config default changed (-want +got):\n%s", diff)
		}
	})
	t.Run("IN-22_strict_does_not_refuse_the_notice", func(t *testing.T) {
		svc := defaultScopeService(t, true, def...)
		if _, err := svc.Enqueue(ctx, thinReq(fullText)); err != nil {
			t.Errorf("Enqueue: %v; the default scope is no finding", err)
		}
	})
	t.Run("IN-22_an_explicit_allow_replaces_the_default", func(t *testing.T) {
		svc := defaultScopeService(t, false, def...)
		got, err := svc.Enqueue(ctx, thinReq(fullText, "cmd/fanin/"))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		if diff := cmp.Diff([]string{"cmd/fanin/"}, got.AllowedPaths); diff != "" {
			t.Errorf("AllowedPaths (-want +got):\n%s", diff)
		}
		if len(got.Warnings) != 0 {
			t.Errorf("warnings = %+v; want none", got.Warnings)
		}
	})
	t.Run("IN-22_no_default_keeps_the_no_allowed_paths_warning", func(t *testing.T) {
		svc := defaultScopeService(t, false)
		got, err := svc.Enqueue(ctx, acceptReq(fullText))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		if len(got.AllowedPaths) != 0 {
			t.Errorf("AllowedPaths = %v; want none", got.AllowedPaths)
		}
		if diff := cmp.Diff([]string{WarnNoScope}, thinCodes(got.Warnings)); diff != "" {
			t.Errorf("warning codes (-want +got):\n%s", diff)
		}
	})
	t.Run("IN-22_an_analysis_and_a_source_without_the_check_get_no_default", func(t *testing.T) {
		svc := defaultScopeService(t, false, def...)
		a, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Analyze: "why?", Check: true})
		if err != nil || len(a.AllowedPaths) != 0 {
			t.Errorf("analysis = %v, %v; want no scope", a.AllowedPaths, err)
		}
		r := thinReq(fullText)
		r.Check = false
		b, err := svc.Enqueue(ctx, r)
		if err != nil || len(b.AllowedPaths) != 0 {
			t.Errorf("unchecked source = %v, %v; want no scope", b.AllowedPaths, err)
		}
	})
	t.Run("IN-22_a_changed_default_applies_to_later_tasks_only", func(t *testing.T) {
		svc := defaultScopeService(t, false, def...)
		first, err := svc.Enqueue(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		cfg := testConfig()
		cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin}
		cfg.Projects[0].DefaultAllowedPaths = []string{"cmd/"}
		svc.cfg = cfg
		second, err := svc.Enqueue(ctx, thinReq(fullText))
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		stored, err := svc.st.Task(ctx, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(def, stored.AllowedPaths); diff != "" {
			t.Errorf("first task scope (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"cmd/"}, second.AllowedPaths); diff != "" {
			t.Errorf("second task scope (-want +got):\n%s", diff)
		}
	})
}
