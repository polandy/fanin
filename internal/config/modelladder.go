package config

import (
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// keyModelLadder is the key of a project's or a worker kind's model ladder (SCENARIOS MC-9).
const keyModelLadder = "model_ladder"

// ModelLadder is the model ladder a task of p climbs, cheapest first: the project's own when every rung is a model
// of p's worker kind, else the kind's; nil when neither has one (SCENARIOS MC-9).
func (c Config) ModelLadder(p Project) []string {
	kind := c.WorkerKinds[p.WorkerKind]
	if len(p.ModelLadder) > 0 && !slices.ContainsFunc(p.ModelLadder, func(m string) bool {
		return !slices.Contains(kind.Models, m)
	}) {
		return p.ModelLadder
	}
	return kind.ModelLadder
}

// ladderChoice is rung level of ladder, the top rung for a level past it.
func ladderChoice(ladder []string, level int) ModelChoice {
	level = min(max(level, 0), len(ladder)-1)
	return ModelChoice{Model: ladder[level], Rule: model.LadderRule(level)}
}

// checkLadder refuses a ladder rung that is no model of kind or an opt-in model; ptr points at the ladder.
func checkLadder(path, ptr, kindName string, kind WorkerKind, ladder []string) error {
	for i, m := range ladder {
		at := fmt.Sprintf("%s/%d", ptr, i)
		if slices.Contains(kind.OptInModels, m) {
			return refErr(path, at, m, ruleModelOptIn, "an opt-in model of kind "+kindName,
				"drop it from "+keyModelLadder+"; only --model selects it")
		}
		if !slices.Contains(kind.Models, m) {
			return refErr(path, at, m, ruleModelKnown, "not a model of kind "+kindName,
				"use one of its models in "+fileWorkerKinds)
		}
	}
	return nil
}
