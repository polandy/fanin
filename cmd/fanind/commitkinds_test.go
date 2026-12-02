package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OC-18: only an opencode worker, by task or project kind, may commit without a PR.
func TestCommitKinds(t *testing.T) {
	cfg := config.Config{Projects: []config.Project{
		{Name: "cc", WorkerKind: kindClaude}, {Name: "plain"}, {Name: "oc", WorkerKind: intake.KindOpencode}}}
	for _, tc := range []struct {
		name, project, kind, wantKind string
		wantOK                        bool
	}{
		{"OC-18_project_kind_claude", "cc", "", kindClaude, false},
		{"OC-18_no_kind_is_claude", "plain", "", kindClaude, false},
		{"OC-18_opencode_project", "oc", "", intake.KindOpencode, true},
		{"OC-18_task_kind_wins", "cc", intake.KindOpencode, intake.KindOpencode, true},
		{"OC-18_deleted_project_task_kind", projGone, intake.KindOpencode, intake.KindOpencode, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := commitKinds(cfg)(model.Task{Project: tc.project, WorkerKind: tc.kind})
			if kind != tc.wantKind || ok != tc.wantOK {
				t.Errorf("commitKinds = %q, %v, want %q, %v", kind, ok, tc.wantKind, tc.wantOK)
			}
		})
	}
}
