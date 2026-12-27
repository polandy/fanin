package config

import (
	"errors"
	"strings"
	"testing"
)

// TestWeakKindMC19: see SCENARIOS MC-19. weak is true for an endpoint kind and false otherwise unless set.
func TestWeakKindMC19(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds string
		kind  string
		want  bool
	}{
		{name: "MC-19_endpoint_default", kinds: endpointKinds(nil), kind: endpointKind, want: true},
		{name: "MC-19_endpoint_off", kinds: endpointKinds(replaced("    default_model: small\n",
			"    default_model: small\n    weak: false\n")), kind: endpointKind},
		{name: "MC-19_plain_default", kinds: kindsYAML, kind: DefaultWorkerKind},
		{name: "MC-19_plain_on", kinds: strings.Replace(kindsYAML, "  claude:\n", "  claude:\n    weak: true\n", 1),
			kind: DefaultWorkerKind, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: tc.kinds}))
			if got := cfg.WorkerKinds[tc.kind].IsWeak(); got != tc.want {
				t.Errorf("IsWeak = %v; want %v", got, tc.want)
			}
		})
	}
	t.Run("MC-19_not_a_bool", func(t *testing.T) {
		kinds := strings.Replace(kindsYAML, "  claude:\n", "  claude:\n    weak: maybe\n", 1)
		if _, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: kinds}))); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v; want ErrInvalid", err)
		}
	})
}

// TestWeakMaxPathsMC19: see SCENARIOS MC-19. intake.weak_max_paths defaults to 3 and is at least 1.
func TestWeakMaxPathsMC19(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want int
	}{
		{name: "MC-19_default", want: 3},
		{name: "MC-19_set", yaml: "intake:\n  weak_max_paths: 7\n", want: 7},
		{name: "MC-19_zero", yaml: "intake:\n  weak_max_paths: 0\n"},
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

// TestChooseModelLeavingWeakKindMC20: see SCENARIOS MC-20. A task on another kind keeps the project's model
// settings; an alias that kind lacks is ErrModel, never its default.
func TestChooseModelLeavingWeakKindMC20(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil),
		fileAlpha: alphaYAML + "worker_kind: local\n"}))
	p, _ := cfg.Project("alpha")
	for _, tc := range []struct {
		name  string
		set   Project
		facts ModelFacts
		want  ModelChoice
		err   error
	}{
		{"MC-20_picked_the_kind_has", Project{}, ModelFacts{Picked: modelHaiku}, ModelChoice{modelHaiku, RulePicked}, nil},
		{"MC-20_picked_the_kind_lacks", Project{}, ModelFacts{Picked: aliasBig}, ModelChoice{}, ErrModel},
		{"MC-20_upgrade_the_kind_has", Project{ModelRules: ModelRules{Upgrade: modelHaiku}}, ModelFacts{Upgrade: true},
			ModelChoice{modelHaiku, RuleFlag}, nil},
		{"MC-20_upgrade_the_kind_lacks", Project{ModelRules: ModelRules{Upgrade: aliasBig}}, ModelFacts{Upgrade: true},
			ModelChoice{}, ErrModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			on := p
			on.WorkerKind, on.ModelRules = DefaultWorkerKind, tc.set.ModelRules
			got, err := cfg.ChooseModel(on, tc.facts)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Errorf("ChooseModel = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
			}
		})
	}
}
