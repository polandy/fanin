package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// autoDecisionWhy is the why of the decision on an auto answer: the class, this answer's number and the class limit.
const autoDecisionWhy = "routine: %s, %d of %d"

// recordAutoAnswer appends auto_answered for fanin's answer to the question q of task and stores it as a
// pending decision by fanind (AU-3).
func recordAutoAnswer(ctx context.Context, tx *store.Tx, task model.Task, q model.OwnerQuestion, option string) error {
	// No question fanin answers names paths, so the project cannot change its class.
	class := Classify(q, task, ClassProject{}).Class
	if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventAutoAnswered, Project: task.Project, TaskID: q.TaskID,
		RunID: q.RunID, Detail: fmt.Sprintf(AutoAnswerDetail, q.TaskID, option),
		Attrs: model.Attrs{model.AttrClass: string(class), model.AttrStopCause: string(q.Cause),
			model.AttrOption: option}}); err != nil {
		return err
	}
	// Read after the append, so the count includes this answer.
	done, err := countSelfHelp(ctx, tx, q.TaskID, class, q.Cause)
	if err != nil {
		return err
	}
	n, limit := done.class, classLimits[class]
	if class == model.StopClassBlocker {
		// The limit is per blocker, not per task.
		n, limit = 1, 1
	}
	_, err = tx.AddDecision(ctx, model.Decision{TaskID: q.TaskID, RunID: q.RunID, Question: q.Question,
		Options: q.Options, Chosen: q.Recommended, Why: fmt.Sprintf(autoDecisionWhy, class, n, limit),
		DecidedBy: model.ActorFanind})
	return err
}
