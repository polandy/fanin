package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
)

// see SCENARIOS UI-3: the run's kind is the task's, else the project's; unknown project or kind leaves it empty.
func TestRunKinds(t *testing.T) {
	cfg := config.Config{
		Projects:    []config.Project{{Name: "p", WorkerKind: "claude"}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {Runtime: config.RuntimeHerdr}, "oc": {Runtime: "headless"}},
	}
	for _, tc := range []struct{ name, project, kind, wantKind, wantRuntime string }{
		{"project kind", "p", "", "claude", config.RuntimeHerdr},
		{"task kind wins", "p", "oc", "oc", "headless"},
		{"deleted project, task kind", "gone", "oc", "oc", "headless"},
		{"deleted project, no kind", "gone", "", "", ""},
		{"unknown kind", "p", "mystery", "mystery", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, rt := runKinds(cfg)(tc.project, tc.kind)
			if kind != tc.wantKind || rt != tc.wantRuntime {
				t.Errorf("runKinds(%q, %q) = %q, %q, want %q, %q", tc.project, tc.kind, kind, rt, tc.wantKind, tc.wantRuntime)
			}
		})
	}
}
