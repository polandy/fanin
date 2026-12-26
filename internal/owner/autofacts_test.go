package owner

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestAutoAnswerFacts(t *testing.T) {
	t.Run("OA-91_the_limit_counts_the_events_and_the_facts_keep_counting_the_answers", func(t *testing.T) {
		e := newEnv(t)
		fn := e.noted()
		e.to(t, "", model.TaskPaused)
		if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t), BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		f, err := e.st.DecisionFacts(context.Background(), taskID)
		if err != nil || f.AutoAnswers != 1 {
			t.Fatalf("facts = %+v (%v), want 1 auto answer", f, err)
		}
		e.earlier(t, model.EventAutoResumed, nil, 1)
		e.pause(t)
		one := Limits{AnswersPerTask: 2, ResumesPerTask: 100}
		e.assertLimit(t, fn, e.stuckOf(t), one, model.LimitAnswersPerTask,
			"fanin answered this task 2 times; the next one is yours")
	})
}
