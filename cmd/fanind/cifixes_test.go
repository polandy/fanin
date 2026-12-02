package main

import "testing"

func TestTouchesJob(t *testing.T) {
	red := []string{"ci / build", "lint"}
	for _, tc := range []struct {
		name, file string
		want       bool
	}{
		{"MG-8_a_workflow_file_touches_every_job", ".github/workflows/ci.yml", true},
		{"MG-8_a_gitea_workflow_file", ".gitea/workflows/test.yaml", true},
		{"MG-8_a_file_named_like_the_failing_check", "scripts/build.sh", true},
		{"MG-8_an_unrelated_file", "internal/sched/sched.go", false},
		{"MG-8_a_file_without_a_name", ".", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := touchesJob(tc.file, red); got != tc.want {
				t.Errorf("touchesJob(%q) = %v, want %v", tc.file, got, tc.want)
			}
		})
	}
}
