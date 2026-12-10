package doctor_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

const (
	preGoAlpha = "path: /r/alpha\nhost: local\nforge: github\nbase: main\nmax_parallel: 1\npre_go_check: scripts/dry.sh\npre_go_check_host: nixos-box\n"
	sshProbe   = "ssh -o BatchMode=yes -o ConnectTimeout=15 nixos-box true"
)

func withPreGoHost(files map[string]string) { files["projects/alpha.yaml"] = preGoAlpha }

// TestDoctorPreGoHostGT13 covers SCENARIOS GT-13: a pre_go_check_host must answer over ssh, else FAIL.
func TestDoctorPreGoHostGT13(t *testing.T) {
	t.Run("GT-13_reachable_host_is_ok", func(t *testing.T) {
		r := healthy()
		r.answers[sshProbe] = ""
		row := find(t, run(t, writeConfig(t, withPreGoHost), r, env), doctor.CheckPreGoHost, projAlpha)
		if row.Status != doctor.OK || !strings.Contains(row.Detail, "nixos-box") {
			t.Errorf("row = %+v, want ok naming the host", row)
		}
	})
	t.Run("GT-13_unreachable_host_fails_with_the_ssh_error", func(t *testing.T) {
		r := healthy()
		r.fails = map[string]error{sshProbe: errors.New("ssh: connect to host nixos-box port 22: No route to host")}
		row := find(t, run(t, writeConfig(t, withPreGoHost), r, env), doctor.CheckPreGoHost, projAlpha)
		if row.Status != doctor.Fail || !strings.Contains(row.Detail, "No route to host") || !strings.Contains(row.Detail, "pre_go_check_host") {
			t.Errorf("row = %+v, want FAIL with the ssh error and the key to fix", row)
		}
	})
	t.Run("GT-13_no_host_no_row", func(t *testing.T) {
		for _, row := range run(t, writeConfig(t, nil), healthy(), env) {
			if row.Check == doctor.CheckPreGoHost {
				t.Errorf("unexpected row %+v for a project without pre_go_check_host", row)
			}
		}
	})
}
