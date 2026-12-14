package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

type fakeWaitInputs struct{ in []model.Input }

func (f fakeWaitInputs) CacheWaitInputs(context.Context, time.Time, time.Time) ([]model.Input, error) {
	return f.in, nil
}

// TestCacheLossReaderTTLPerKindSF46: see SCENARIOS SF-46. The same 30 minute owner wait is lost for a project whose kind
// keeps the 5m cache and kept for one whose kind asks for 1h.
func TestCacheLossReaderTTLPerKindSF46(t *testing.T) {
	at := func(min int) time.Time { return time.Date(2026, 12, 1, 8, min, 0, 0, time.UTC) }
	input := func(task model.TaskID, project string) model.Input {
		mk := func(min int, typ model.EventType) model.Event {
			return model.Event{Type: typ, Project: project, TaskID: task, At: at(min), RunID: model.RunID(task) + "-1",
				Attrs: model.Attrs{model.AttrKind: string(model.QuestionReal)}}
		}
		return model.Input{Task: task, Events: []model.Event{mk(0, model.EventRunStarted), mk(5, model.EventQuestionAsked),
			mk(35, model.EventQuestionAnswered)}}
	}
	cfg := config.Config{
		WorkerKinds: map[string]config.WorkerKind{"short": {}, "long": {CacheTTL: "1h"}},
		Projects:    []config.Project{{Name: "p5", WorkerKind: "short"}, {Name: "p1", WorkerKind: "long"}},
	}
	r := newCacheLossReader(fakeWaitInputs{[]model.Input{input("t5", "p5"), input("t1", "p1")}}, cfg)
	rows, err := r.CacheLosses(context.Background(), at(-60), at(120))
	if err != nil {
		t.Fatal(err)
	}
	lost := map[string]int{}
	for _, row := range rows {
		lost[row.Project] = row.Lost
	}
	if diff := cmp.Diff(map[string]int{"p5": 1, "p1": 0}, lost); diff != "" {
		t.Errorf("lost waits by project (-want +got):\n%s", diff)
	}
}
