package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestFullChecks covers SCENARIOS GH-118: a project lists its costly checks; a name that can never be green and a
// forge whose gate does not read the list are refused.
func TestFullChecks(t *testing.T) {
	t.Run("GH-118_the_project_lists_full_checks", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  full_checks: [e2e, render]\n"}))
		alpha, _ := cfg.Project("alpha")
		beta, _ := cfg.Project("beta")
		if diff := cmp.Diff([]string{"e2e", "render"}, alpha.Gate.FullChecks); diff != "" {
			t.Errorf("full_checks (-want +got):\n%s", diff)
		}
		if beta.Gate.FullChecks != nil {
			t.Errorf("full_checks of beta = %v, want none by default", beta.Gate.FullChecks)
		}
	})
	for _, tc := range []struct {
		name, file, text string
		want             []string
	}{
		{"GH-118_an_empty_name", fileAlpha, alphaYAML + "gate:\n  full_checks: [\"\"]\n", []string{"full_checks"}},
		{"GH-118_a_name_twice", fileAlpha, alphaYAML + "gate:\n  full_checks: [e2e, e2e]\n", []string{"full_checks"}},
		{"GH-119_a_status_of_fanin", fileAlpha, alphaYAML + "gate:\n  full_checks: [e2e, fanin/full]\n",
			[]string{"/gate/full_checks/1", `"fanin/full"`, ruleFullChecks}},
		{"GH-118_a_gitea_project", fileBeta, betaYAML + "gate:\n  full_checks: [e2e]\n",
			[]string{"/gate/full_checks", `"e2e"`, ruleFullChecks, "GitHub"}},
	} {
		t.Run(tc.name+"_is_refused", func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{tc.file: tc.text})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}
