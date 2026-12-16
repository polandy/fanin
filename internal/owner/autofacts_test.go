package owner

import (
	"context"
	"errors"
	"testing"
)

func TestAutoAnswerFacts(t *testing.T) {
	t.Run("OA-91_the_limit_counts_the_task_facts_not_its_events", func(t *testing.T) {
		e := newEnv(t)
		for i := range AutoAnswerLimit {
			e.pause(t)
			if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t)); err != nil {
				t.Fatalf("auto answer %d: %v", i+1, err)
			}
		}
		f, err := e.st.DecisionFacts(context.Background(), taskID)
		if err != nil || f.AutoAnswers != AutoAnswerLimit {
			t.Fatalf("facts = %+v (%v), want %d auto answers", f, err, AutoAnswerLimit)
		}
		e.pause(t)
		if err := e.svc.AutoAnswer(context.Background(), e.stuckOf(t)); !errors.Is(err, ErrAutoRefused) {
			t.Errorf("AutoAnswer at the limit = %v, want ErrAutoRefused", err)
		}
	})
}
