package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
)

const (
	kindClaude   = "claude"
	kindOC       = "oc"
	runtimeNoTTY = "headless"
	projGone     = "gone"
	kindMystery  = "mystery"
)

// see SCENARIOS UI-3: the run's kind is the task's, else the project's; unknown project or kind leaves it empty.
func TestRunKinds(t *testing.T) {
	cfg := config.Config{
		Projects:    []config.Project{{Name: "p", WorkerKind: kindClaude}},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Runtime: config.RuntimeHerdr}, kindOC: {Runtime: runtimeNoTTY}},
	}
	for _, tc := range []struct{ name, project, kind, wantKind, wantRuntime string }{
		{"project kind", "p", "", kindClaude, config.RuntimeHerdr},
		{"task kind wins", "p", kindOC, kindOC, runtimeNoTTY},
		{"deleted project, task kind", projGone, kindOC, kindOC, runtimeNoTTY},
		{"deleted project, no kind", projGone, "", "", ""},
		{"unknown kind", "p", kindMystery, kindMystery, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, rt := runKinds(cfg)(tc.project, tc.kind)
			if kind != tc.wantKind || rt != tc.wantRuntime {
				t.Errorf("runKinds(%q, %q) = %q, %q, want %q, %q", tc.project, tc.kind, kind, rt, tc.wantKind, tc.wantRuntime)
			}
		})
	}
}
