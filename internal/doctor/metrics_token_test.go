package doctor_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

// see SCENARIOS OB-47: unconfigured is off; an empty variable or the value of another token fails.
func TestOB47MetricsToken(t *testing.T) {
	const name, secret = "FANIN_METRICS_TOKEN", "metrics-doctor-secret"
	const queue, queueSecret = "FANIN_QUEUE_TOKEN", "metrics-test-queue-secret"
	configured := func(files map[string]string) {
		files["fanin.yaml"] += "metrics_token_env: " + name + "\nqueue_token_env: " + queue + "\n"
	}
	for _, tc := range []struct {
		name   string
		mutate func(map[string]string)
		value  string
		status doctor.Status
		detail string
	}{
		{"unconfigured_is_off", nil, "", doctor.Skip, "off"},
		{"set_is_ok", configured, secret, doctor.OK, name},
		{"an_empty_variable_fails", configured, "", doctor.Fail, name + " is empty"},
		{"the_owner_token_fails", configured, "owner-doctor-secret", doctor.Fail, "owner_token_env"},
		{"the_queue_token_fails", configured, queueSecret, doctor.Fail, "queue_token_env"},
		{"the_confirm_token_fails", configured, env("FANIN_CONFIRM_TOKEN"), doctor.Fail, "owner_confirm_token_env"},
	} {
		t.Run("OB-47_"+tc.name, func(t *testing.T) {
			getenv := func(n string) string {
				switch n {
				case name:
					return tc.value
				case "FANIN_OWNER_TOKEN":
					return "owner-doctor-secret"
				case queue:
					return queueSecret
				}
				return env(n)
			}
			got := find(t, run(t, writeConfig(t, tc.mutate), healthy(), getenv), doctor.CheckMetricsToken, "")
			if got.Status != tc.status || !strings.Contains(got.Detail, tc.detail) {
				t.Errorf("metrics-token = %s %q, want %s naming %q", got.Status, got.Detail, tc.status, tc.detail)
			}
			if tc.value != "" && strings.Contains(got.Detail, tc.value) {
				t.Errorf("metrics-token detail %q holds the token", got.Detail)
			}
		})
	}
}
