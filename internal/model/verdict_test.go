package model_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

var verdictAt = time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

// TestGateVerdict covers the structured gate_verdict detail and the old ready line (see SCENARIOS UI-11).
func TestGateVerdict(t *testing.T) {
	t.Run("UI-11_a_structured_verdict_round_trips_and_renders_its_old_line", func(t *testing.T) {
		v := model.GateVerdict{Gate: "github", State: model.VerdictGreen, Ready: true, PR: 42, Repo: "o/r",
			Head: "abc123", Summary: "GREEN fix it; changes more than docs, the owner's go merges",
			Reviewer: "fanin/review", At: verdictAt}
		detail, err := v.Detail()
		if err != nil {
			t.Fatalf("Detail: %v", err)
		}
		got, err := model.ParseGateVerdict(detail, verdictAt.Add(time.Hour))
		if err != nil {
			t.Fatalf("ParseGateVerdict(%q): %v", detail, err)
		}
		if diff := cmp.Diff(v, got); diff != "" {
			t.Errorf("round trip (-want +got):\n%s", diff)
		}
		if want := "ready #42: " + v.Summary; got.Line() != want {
			t.Errorf("Line = %q, want %q", got.Line(), want)
		}
		v.Ready = false
		if want := "green #42: " + v.Summary; v.Line() != want {
			t.Errorf("Line = %q, want %q", v.Line(), want)
		}
	})

	old := []struct {
		name, detail string
		want         model.GateVerdict
	}{
		{"UI-11_an_old_ready_line_parses_as_green_and_ready", "ready #17: GREEN code fix; changes code",
			model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: 17, Summary: "GREEN code fix; changes code",
				At: verdictAt}},
		{"UI-11_an_old_green_line_parses_as_green_and_not_ready", "green #9: GREEN docs x (docs only)",
			model.GateVerdict{State: model.VerdictGreen, PR: 9, Summary: "GREEN docs x (docs only)", At: verdictAt}},
		{"UI-11_an_old_gate_unread_line_parses_as_pending", "ready #3: " + model.GateUnreadNote,
			model.GateVerdict{State: model.VerdictPending, Ready: true, PR: 3, Summary: model.GateUnreadNote,
				At: verdictAt}},
	}
	for _, tc := range old {
		t.Run(tc.name, func(t *testing.T) {
			got, err := model.ParseGateVerdict(tc.detail, verdictAt)
			if err != nil {
				t.Fatalf("ParseGateVerdict(%q): %v", tc.detail, err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("verdict (-want +got):\n%s", diff)
			}
			if got.Line() != tc.detail {
				t.Errorf("Line = %q, want the old detail %q", got.Line(), tc.detail)
			}
		})
	}

	bad := []struct{ name, detail string }{
		{"UI-11_JSON_that_does_not_decode", `{"gate":"github","pr":`},
		{"UI-11_JSON_with_an_unknown_field", `{"gate":"github","state":"green","pr":4,"summary":"x","extra":1}`},
		{"UI-11_JSON_with_an_unknown_state", `{"gate":"github","state":"amber","pr":4,"summary":"x"}`},
		{"UI-11_JSON_without_a_PR_number", `{"gate":"github","state":"green","pr":0,"summary":"x"}`},
		{"UI-11_a_ready_line_without_a_PR_number", "ready #abc: GREEN"},
		{"UI-11_a_ready_line_without_a_summary", "ready #4"},
		{"UI-11_a_line_of_no_known_form", "PENDING #18: checks running"},
		{"UI-11_an_empty_detail", ""},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if v, err := model.ParseGateVerdict(tc.detail, verdictAt); !errors.Is(err, model.ErrMalformedVerdict) {
				t.Errorf("ParseGateVerdict(%q) = %+v, %v; want ErrMalformedVerdict", tc.detail, v, err)
			}
		})
	}
}
