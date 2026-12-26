package model_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const workerClass = "worker"

var autonomyAt = time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)

func autonomyEvent(min int, task model.TaskID, typ model.EventType, attrs model.Attrs) model.Event {
	return model.Event{Type: typ, Project: "p", TaskID: task, At: autonomyAt.Add(time.Duration(min) * time.Minute),
		Attrs: attrs}
}

// TestAutonomyRowsAU40: see SCENARIOS AU-40. Class and limit come from the attrs, an event without them counts
// under "other", fanind's scope refusals count not at all, and a wait is that of the question answered.
func TestAutonomyRowsAU40(t *testing.T) {
	asked := func(min int, task model.TaskID, kind model.QuestionClass) model.Event {
		return autonomyEvent(min, task, model.EventQuestionAsked, model.Attrs{model.AttrKind: string(kind)})
	}
	answered := func(min int, task model.TaskID, by model.Answerer, class string) model.Event {
		a := model.Attrs{model.AttrKind: string(model.QuestionReal), model.AttrAnsweredBy: string(by)}
		if class != "" {
			a[model.AttrClass] = class
		}
		return autonomyEvent(min, task, model.EventQuestionAnswered, a)
	}
	got := model.AutonomyRows([]model.Event{
		autonomyEvent(1, "a", model.EventAutoAnswered, model.Attrs{model.AttrClass: workerClass}),
		autonomyEvent(2, "a", model.EventAutoAnswered, nil),
		autonomyEvent(3, "a", model.EventAutoRefused, model.Attrs{model.AttrClass: workerClass, model.AttrLimit: "class"}),
		autonomyEvent(4, "a", model.EventAutoRefused, model.Attrs{model.AttrClass: "secret"}),
		autonomyEvent(5, "a", model.EventAutoRefused, nil),
		autonomyEvent(6, "a", model.EventAutoRefused, model.Attrs{model.AttrRule: "protected", model.AttrQuestion: "q"}),
		asked(10, "a", model.QuestionReal),
		asked(11, "b", model.QuestionReal),
		answered(20, "a", model.AnswererOwner, "secret"),
		answered(31, "b", model.AnswererOrchestrator, ""),
		asked(40, "a", model.QuestionReal),
		answered(41, "a", model.AnswererAuto, workerClass),
		asked(50, "a", model.QuestionArtefact),
		autonomyEvent(51, "a", model.EventQuestionAnswered, model.Attrs{
			model.AttrKind: string(model.QuestionArtefact), model.AttrAnsweredBy: string(model.AnswererOwner)}),
		autonomyEvent(60, "c", model.EventQuestionAsked,
			model.Attrs{model.AttrKind: string(model.QuestionReal), model.AttrQuestion: "first"}),
		autonomyEvent(160, "c", model.EventQuestionAsked,
			model.Attrs{model.AttrKind: string(model.QuestionReal), model.AttrQuestion: "second"}),
		autonomyEvent(170, "c", model.EventQuestionAnswered, model.Attrs{model.AttrKind: string(model.QuestionReal),
			model.AttrAnsweredBy: string(model.AnswererOwner), model.AttrClass: workerClass, model.AttrQuestion: "second"}),
		autonomyEvent(180, "c", model.EventQuestionAnswered, model.Attrs{model.AttrKind: string(model.QuestionReal),
			model.AttrAnsweredBy: string(model.AnswererOwner), model.AttrClass: "secret", model.AttrQuestion: "first"}),
	})
	row := func(min int, task model.TaskID, m model.Measure, class, limit string, secs float64) model.AutonomyRow {
		return model.AutonomyRow{TaskID: task, Project: "p", Measure: m, Class: class, Limit: limit, Seconds: secs,
			At: autonomyAt.Add(time.Duration(min) * time.Minute)}
	}
	want := []model.AutonomyRow{
		row(1, "a", model.MeasureAutoAnswers, workerClass, "", 0),
		row(2, "a", model.MeasureAutoAnswers, "other", "", 0),
		row(3, "a", model.MeasureAutoRefusals, workerClass, "class", 0),
		row(4, "a", model.MeasureAutoRefusals, "secret", model.LimitNone, 0),
		row(5, "a", model.MeasureAutoRefusals, "other", "other", 0),
		row(20, "a", model.MeasureOwnerWait, "secret", "", 600),
		row(31, "b", model.MeasureOwnerWait, "other", "", 1200),
		row(170, "c", model.MeasureOwnerWait, workerClass, "", 600),
		row(180, "c", model.MeasureOwnerWait, "secret", "", 7200),
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("AutonomyRows (-want +got):\n%s", d)
	}
}
