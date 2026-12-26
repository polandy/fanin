package model

import (
	"errors"
	"testing"
)

// TestStopCause covers SCENARIOS AU-1.
func TestStopCause(t *testing.T) {
	q := OwnerQuestion{Kind: QuestionStuck, Question: "alpha: stuck", Options: []Option{{Label: "a"}, {Label: "b"}}}

	t.Run("AU-1_a_question_needs_a_known_cause", func(t *testing.T) {
		for _, cause := range []StopCause{"", "nap"} {
			q.Cause = cause
			if err := q.Validate(); !errors.Is(err, ErrInvalidQuestion) {
				t.Errorf("Validate with cause %q = %v, want ErrInvalidQuestion", cause, err)
			}
		}
		for _, cause := range AllStopCauses {
			q.Cause = cause
			if err := q.Validate(); err != nil {
				t.Errorf("Validate with cause %q: %v", cause, err)
			}
		}
	})

	t.Run("AU-1_an_unknown_cause_does_not_parse", func(t *testing.T) {
		if _, err := ParseStopCause("nap"); !errors.Is(err, ErrUnknownValue) {
			t.Errorf("ParseStopCause = %v, want ErrUnknownValue", err)
		}
	})

	t.Run("AU-1_the_cause_of_a_task_state_event", func(t *testing.T) {
		cases := []struct {
			name  string
			attrs Attrs
			want  StopCause
			ok    bool
		}{
			{"recorded", Attrs{AttrStopCause: string(StopWorker)}, StopWorker, true},
			{"recorded_before_the_cause", Attrs{AttrRetryable: AttrTrue}, StopTransient, true},
			{"none", nil, "", false},
		}
		for _, c := range cases {
			got, ok, err := StopCauseOf(c.attrs)
			if err != nil || got != c.want || ok != c.ok {
				t.Errorf("%s: StopCauseOf = %q %t %v, want %q %t", c.name, got, ok, err, c.want, c.ok)
			}
		}
		if _, _, err := StopCauseOf(Attrs{AttrStopCause: "nap"}); !errors.Is(err, ErrUnknownValue) {
			t.Errorf("unknown recorded cause = %v, want ErrUnknownValue", err)
		}
	})
}
