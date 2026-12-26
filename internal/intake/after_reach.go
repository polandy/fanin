package intake

import (
	"context"
	"errors"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// checkEnd refuses a wait whose superseded_by chain ends in an archived canceled task: nothing changes that task any
// more, so no level is ever met (SCENARIOS XP-7b).
func checkEnd(ctx context.Context, tx *store.Tx, dep model.TaskID) error {
	end, err := model.ResolveAfter(dep, func(id model.TaskID) (model.Task, error) { return tx.TaskRef(ctx, id) })
	if err != nil || end.State != model.TaskCanceled {
		return err
	}
	// A canceled task that is still live can be superseded later, which moves the wait.
	if _, err := tx.Task(ctx, end.ID); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return invalidf("after %q: %s was canceled, has no replacement and is archived, so this wait is never met. "+
		"Drop %s from after.", dep, end.ID, dep)
}

// checkReach refuses a wait on target at level when the level can never be met (SCENARIOS XP-7); only verified asks
// for more than an end, started for less. An archived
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
	return model.Task{AfterVerified: r.AfterVerified, AfterStarted: r.AfterStarted}.LevelOf(dep)
}
