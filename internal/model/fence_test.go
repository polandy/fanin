package model

import "testing"

// see SCENARIOS SC-61
func TestTaskFenced(t *testing.T) {
	for name, tc := range map[string]struct {
		task Task
		want bool
	}{
		"SC-61_learn":             {Task{ID: "t1", Labels: []string{LabelLearn}}, true},
		"SC-61_webhook":           {Task{ID: "t1", Labels: []string{LabelWebhook}}, true},
		"SC-61_verify_maintain":   {Task{ID: "t1", Labels: []string{LabelVerifyMaintain}}, true},
		"SC-61_an_old_issue_task": {Task{ID: "alpha-issue-7", Project: "alpha"}, true},
		"SC-61_an_old_alert_task": {Task{ID: "alpha-alert-0a", Project: "alpha"}, true},
		"SC-61_an_owner_task":     {Task{ID: "alpha-7", Project: "alpha", Labels: []string{"ui"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.task.Fenced(); got != tc.want {
				t.Errorf("Fenced = %t, want %t", got, tc.want)
			}
		})
	}
}
