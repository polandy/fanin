package config

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// ladderKinds is kindsYAML with a model ladder on the claude kind.
var ladderKinds = strings.Replace(kindsYAML, "    default_model: sonnet\n",
	"    default_model: sonnet\n    model_ladder: [haiku, sonnet, opus]\n", 1)

// see SCENARIOS MC-9
//
// TestModelLadder covers SCENARIOS MC-9 and MC-11 in the config: a ladder wins over every rule but the owner's
// model, picks the rung of the task's level, the top one past it; a project's own ladder wins over its kind's; a bad
// rung is a config error naming the key.
func TestModelLadder(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: ladderKinds, fileAlpha: alphaYAML + rulesBlock +
		"worker_model: opus\n"}))
	p, _ := cfg.Project("alpha")
	for _, tc := range []struct {
		name      string
		facts     ModelFacts
		wantModel string
		wantRule  string
	}{
		{"MC-9_first_rung_wins_over_the_rules", ModelFacts{Shape: "pr", Upgrade: true, Labels: []string{labelRisky}},
			modelHaiku, model.LadderRule(0)},
		{"MC-9_the_level_picks_the_rung", ModelFacts{Shape: "pr", Level: 1}, modelSonnet, model.LadderRule(1)},
		{"MC-9_past_the_top_stays_on_top", ModelFacts{Shape: "pr", Level: 7}, modelOpus, model.LadderRule(2)},
		{"MC-11_the_owner_pins", ModelFacts{Shape: "pr", Owner: modelSonnet, Level: 2}, modelSonnet, RuleOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cfg.ChooseModel(p, tc.facts)
			if err != nil || got.Model != tc.wantModel || got.Rule != tc.wantRule {
				t.Errorf("ChooseModel = %+v, %v; want %s by %s", got, err, tc.wantModel, tc.wantRule)
			}
		})
	}
	t.Run("MC-9_a_project_ladder_wins_over_the_kind", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: ladderKinds,
			fileAlpha: alphaYAML + "model_ladder: [sonnet, opus]\n"}))
		p, _ := cfg.Project("alpha")
		if got := cfg.ModelLadder(p); strings.Join(got, ",") != "sonnet,opus" {
			t.Errorf("ModelLadder = %v, want the project's", got)
		}
		other := p
		other.WorkerKind = RuntimeHeadless
		if got := cfg.ModelLadder(other); len(got) != 0 {
			t.Errorf("ModelLadder of a kind without the rungs = %v, want the kind's none", got)
		}
	})
	t.Run("MC-9_no_ladder_keeps_the_rules", func(t *testing.T) {
		cfg, p := rulesProject(t, rulesBlock)
		got, err := cfg.ChooseModel(p, ModelFacts{Shape: "pr", Upgrade: true, Level: 2})
		if err != nil || got.Model != modelOpus || got.Rule != RuleFlag {
			t.Errorf("ChooseModel = %+v, %v; want opus by %s", got, err, RuleFlag)
		}
	})
	for _, tc := range []struct{ name, kinds, project, ptr string }{
		{"MC-9_kind_rung_outside_models", strings.Replace(ladderKinds, "model_ladder: [haiku, sonnet, opus]", "model_ladder: [haiku, gpt]", 1),
			"", "/kinds/claude/model_ladder/1"},
		{"MC-9_kind_opt_in_rung", strings.Replace(optInKinds, "    default_model: sonnet\n",
			"    default_model: sonnet\n    model_ladder: [sonnet, fable]\n", 1), "", "/kinds/claude/model_ladder/1"},
		{"MC-9_project_rung_outside_models", kindsYAML, "model_ladder: [haiku, gpt]\n", "/model_ladder/1"},
		{"MC-9_a_one_rung_ladder", kindsYAML, "model_ladder: [haiku]\n", "model_ladder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: tc.kinds, fileAlpha: alphaYAML + tc.project})))
			if err == nil || !strings.Contains(err.Error(), tc.ptr) {
				t.Errorf("Load = %v, want an error naming %s", err, tc.ptr)
			}
		})
	}
}
