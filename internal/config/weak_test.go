package config

import (
	"errors"
	"strings"
	"testing"
)

// TestWeakKindMC16: see SCENARIOS MC-16. weak is true for an endpoint kind and false otherwise unless set.
func TestWeakKindMC16(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds string
		kind  string
		want  bool
	}{
		{name: "MC-16_endpoint_default", kinds: endpointKinds(nil), kind: endpointKind, want: true},
		{name: "MC-16_endpoint_off", kinds: endpointKinds(replaced("    default_model: small\n",
			"    default_model: small\n    weak: false\n")), kind: endpointKind},
		{name: "MC-16_plain_default", kinds: kindsYAML, kind: DefaultWorkerKind},
		{name: "MC-16_plain_on", kinds: strings.Replace(kindsYAML, "  claude:\n", "  claude:\n    weak: true\n", 1),
			kind: DefaultWorkerKind, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: tc.kinds}))
			if got := cfg.WorkerKinds[tc.kind].IsWeak(); got != tc.want {
				t.Errorf("IsWeak = %v; want %v", got, tc.want)
			}
		})
	}
	t.Run("MC-16_not_a_bool", func(t *testing.T) {
		kinds := strings.Replace(kindsYAML, "  claude:\n", "  claude:\n    weak: maybe\n", 1)
		if _, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: kinds}))); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v; want ErrInvalid", err)
		}
	})
}

// TestWeakMaxPathsMC16: see SCENARIOS MC-16. intake.weak_max_paths defaults to 3 and is at least 1.
func TestWeakMaxPathsMC16(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want int
	}{
		{name: "MC-16_default", want: 3},
		{name: "MC-16_set", yaml: "intake:\n  weak_max_paths: 7\n", want: 7},
		{name: "MC-16_zero", yaml: "intake:\n  weak_max_paths: 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml})))
			if tc.want == 0 {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("Load = %v; want ErrInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			p, _ := cfg.Project("alpha")
			if p.Intake.WeakMaxPaths != tc.want {
				t.Errorf("weak_max_paths = %d; want %d", p.Intake.WeakMaxPaths, tc.want)
			}
		})
	}
}

// TestChooseModelLeavingWeakKindMC17: see SCENARIOS MC-17. The model settings of a weak project kind name its
// aliases, so a task on another kind takes that kind's default.
func TestChooseModelLeavingWeakKindMC17(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil),
		fileAlpha: alphaYAML + "worker_kind: local\nworker_model: big\nmodel: small\nmodel_rules:\n  shapes: {pr: big}\n"}))
	p, _ := cfg.Project("alpha")
	for _, tc := range []struct {
		name  string
		kind  string
		facts ModelFacts
		want  ModelChoice
	}{
		{"MC-17_on_the_project_kind", endpointKind, ModelFacts{Shape: "pr"}, ModelChoice{aliasBig, RuleWorkerModel}},
		{"MC-17_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Picked: aliasBig},
			ModelChoice{modelSonnet, RuleDefault}},
		{"MC-17_picked_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Picked: modelHaiku},
			ModelChoice{modelHaiku, RulePicked}},
		{"MC-17_owner_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Owner: modelHaiku},
			ModelChoice{modelHaiku, RuleOwner}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			on := p
			on.WorkerKind = tc.kind
			got, err := cfg.ChooseModel(on, tc.facts)
			if err != nil || got != tc.want {
				t.Errorf("ChooseModel = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}
