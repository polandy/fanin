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

// TestChooseModelLeavingWeakKindMC20: see SCENARIOS MC-20. The model settings of a weak project kind name its
// aliases, so a task on another kind takes that kind's default.
func TestChooseModelLeavingWeakKindMC20(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil),
		fileAlpha: alphaYAML + "worker_kind: local\nworker_model: big\nmodel: small\nmodel_rules:\n  shapes: {pr: big}\n"}))
	p, _ := cfg.Project("alpha")
	for _, tc := range []struct {
		name  string
		kind  string
		facts ModelFacts
		want  ModelChoice
	}{
		{"MC-20_on_the_project_kind", endpointKind, ModelFacts{Shape: "pr"}, ModelChoice{aliasBig, RuleWorkerModel}},
		{"MC-20_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Picked: aliasBig},
			ModelChoice{modelSonnet, RuleDefault}},
		{"MC-20_picked_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Picked: modelHaiku},
			ModelChoice{modelHaiku, RulePicked}},
		{"MC-20_owner_on_another_kind", DefaultWorkerKind, ModelFacts{Shape: "pr", Owner: modelHaiku},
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

// see SCENARIOS MC-20. The submitter's upgrade flag is honoured on the kind the task left for.
func TestUpgradeFlagLeavingWeakKindMC20(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(nil),
		fileAlpha: alphaYAML + "worker_kind: local\nworker_model: small\nmodel_rules:\n  upgrade: big\n"}))
	p, _ := cfg.Project("alpha")
	for _, tc := range []struct {
		name    string
		kind    string
		upgrade string
		want    ModelChoice
		err     error
	}{
		{"MC-20_flag_on_the_project_kind", endpointKind, aliasBig, ModelChoice{aliasBig, RuleFlag}, nil},
		{"MC-20_flag_on_another_kind", DefaultWorkerKind, modelHaiku, ModelChoice{modelHaiku, RuleFlag}, nil},
		{"MC-20_flag_with_an_alias_the_kind_lacks", DefaultWorkerKind, aliasBig, ModelChoice{}, ErrModel},
		{"MC-20_flag_without_an_upgrade_model", DefaultWorkerKind, "", ModelChoice{modelSonnet, RuleDefault}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			on := p
			on.WorkerKind, on.ModelRules.Upgrade = tc.kind, tc.upgrade
			got, err := cfg.ChooseModel(on, ModelFacts{Shape: "pr", Upgrade: true})
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Errorf("ChooseModel = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
			}
		})
	}
}
