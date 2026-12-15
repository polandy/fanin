package doctor_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

// see SCENARIOS OA-75
func TestConfirmTokenCheck(t *testing.T) {
	const same = "shared"
	for _, tc := range []struct {
		name   string
		mutate func(map[string]string)
		env    func(string) string
		want   doctor.Status
		detail string
	}{
		{"OA-75_unset_fails", func(f map[string]string) {
			f["fanin.yaml"] = "listen: 127.0.0.1:7420\nstore: fanin.db\nowner_token_env: FANIN_OWNER_TOKEN\n"
		}, env, doctor.Fail, "owner_confirm_token_env is not set"},
		{"OA-75_empty_variable_fails", nil, func(string) string { return "" }, doctor.Fail, "is empty"},
		{"OA-75_the_owner_token_value_fails", nil, func(n string) string {
			if n == "FANIN_CONFIRM_TOKEN" || n == "FANIN_OWNER_TOKEN" {
				return same
			}
			return ""
		}, doctor.Fail, "holds the owner token"},
		{"OA-75_a_distinct_value_is_ok", nil, env, doctor.OK, "is set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := find(t, run(t, writeConfig(t, tc.mutate), healthy(), tc.env), doctor.CheckConfirmToken, "")
			if r.Status != tc.want || !strings.Contains(r.Detail, tc.detail) {
				t.Errorf("confirm-token = %s (%s), want %s with %q", r.Status, r.Detail, tc.want, tc.detail)
			}
		})
	}
}
