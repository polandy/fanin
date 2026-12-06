package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestQuestionRecommendationAgrees covers CH-39: a question whose text names a recommendation recommends that option.
func TestQuestionRecommendationAgrees(t *testing.T) {
	p := config.Project{Name: projAlpha, MaxParkedPRs: 1}
	open := []model.OpenPR{{Task: "a1", PR: 7}}
	skips := []skip{{task: "a1", reason: "waits", action: "merge or close PR #7"}}
	tests := []struct {
		name string
		q    model.OwnerQuestion
		want string
	}{
		{"CH-39_parked_ceiling", parkedQuestion(p.Name, "ceiling", ceilingText(p, open, open), parkedAct), parkedAct},
		{"CH-39_parked_fix_lane", parkedQuestion(p.Name, "f1", "Recommended: unpark it.", "Unpark f1"), "Unpark f1"},
		{"CH-39_stalled", stalledQuestion(p.Name, "a1", stalledText(p.Name, 0, skips), skips[0].action, stalledKeepHint),
			stalledAct},
		{"CH-39_deadlock", stalledQuestion(p.Name, "a1", deadlockText(p.Name, []model.Skip{{Task: "a1", Action: "lift"}}),
			"lift", deadlockKeepHint), stalledAct},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(tt.q.Question, "Recommended: ") {
				t.Fatalf("question = %q, want a recommendation in the text", tt.q.Question)
			}
			if got := tt.q.Options[tt.q.Recommended].Label; got != tt.want {
				t.Errorf("recommended option = %q, want %q, the one the text recommends", got, tt.want)
			}
		})
	}
}
