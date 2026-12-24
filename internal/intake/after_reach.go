package intake

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// checkReach refuses a wait on target at level when the level can never be met (SCENARIOS XP-7). An archived
// target is a tombstone, which keeps neither its shape nor its check result.
func checkReach(cfg config.Config, target model.Task, archived bool, level model.AfterLevel) error {
	if level != model.AfterVerified {
		return nil
	}
	var why string
	p, ok := cfg.Project(target.Project)
	switch {
	case archived:
		why = string(target.ID) + " is archived and its check result is no longer kept"
	case target.Shape != model.ShapePR:
		why = string(target.ID) + " ends without a merge"
	case !ok || p.PostMergeHook == "":
		why = "project " + target.Project + " has no post_merge_hook, so nothing is checked after its merge"
	default:
		return nil
	}
	return invalidf("after %q: %s. Write %s.", string(target.ID)+model.AfterLevelSep+string(level), why, target.ID)
}

// levelOf is the level r waits for dep at.
func (r TaskRequest) levelOf(dep model.TaskID) model.AfterLevel {
	task := model.Task{AfterVerified: r.AfterVerified}
	if task.NeedsVerified(dep) {
		return model.AfterVerified
	}
	return model.AfterMerged
}
