package doctor_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
)

// see SCENARIOS OB-47: unconfigured is off; an empty variable or the value of another token fails.
func TestOB47MetricsToken(t *testing.T) {
	const name, secret = "FANIN_METRICS_TOKEN", "metrics-doctor-secret-0123456789abc"
	const queue, queueSecret = "FANIN_QUEUE_TOKEN", "queue-doctor-secret-0123456789abcdef"
	const proxy, proxySecret = "PROXY_SECRET", "proxy-doctor-secret-0123456789abcdef"
	const ownerSecret = "owner-doctor-secret-0123456789abcdef"
	const ownerName, confirmName = "FANIN_OWNER_TOKEN", "FANIN_CONFIRM_TOKEN"
	minimum := strings.Repeat("k", config.MinMetricsTokenLen)
	configured := func(files map[string]string) {
		files["fanin.yaml"] += "metrics_token_env: " + name + "\nqueue_token_env: " + queue + "\ntrusted_proxy:\n" +
			"  cidrs: [192.0.2.10/32]\n  user_header: X-User\n  secret_header: X-Proxy-Secret\n  secret_env: " + proxy + "\n"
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
		{"the_owner_token_fails", configured, ownerSecret, doctor.Fail, ownerName},
		{"the_queue_token_fails", configured, queueSecret, doctor.Fail, queue},
		{"the_confirm_token_fails", configured, env(confirmName), doctor.Fail, confirmName},
		{"OB-49_the_proxy_secret_fails", configured, proxySecret, doctor.Fail, proxy},
		{"OB-49_one_below_the_minimum_fails", configured, minimum[1:], doctor.Fail, strconv.Itoa(config.MinMetricsTokenLen)},
		{"OB-49_exactly_the_minimum_is_ok", configured, minimum, doctor.OK, name},
	} {
		t.Run("OB-47_"+tc.name, func(t *testing.T) {
			getenv := func(n string) string {
				switch n {
				case name:
					return tc.value
				case ownerName:
					return ownerSecret
				case proxy:
					return proxySecret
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
