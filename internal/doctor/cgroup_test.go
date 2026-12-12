package doctor_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

// fakeCgroups answers the cgroup file of a pid from a map; a pid not in it is unreadable.
type fakeCgroups map[int]string

func (f fakeCgroups) Cgroup(pid int) (string, error) {
	if c, ok := f[pid]; ok {
		return c, nil
	}
	return "", fmt.Errorf("open /proc/%d/cgroup: %w", pid, errors.New("permission denied"))
}

const (
	cmdPgrepHC    = "pgrep -x hc"
	cmdPgrepHerdr = "pgrep -x herdr"
	pid41         = "41\n"
	cgroupFanind  = "0::/system.slice/fanind.service\n"
	cgroupUser    = "0::/user.slice/app.slice/hc.service\n"
)

// TestDoctorServiceCgroup covers SCENARIOS HC-24: hc and herdr must run outside the cgroup of fanind's unit.
func TestDoctorServiceCgroup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pgrep   map[string]string
		cgroups fakeCgroups
		status  doctor.Status
		want    []string
	}{
		{"HC-24_hc_outside_the_unit_is_ok", map[string]string{cmdPgrepHC: pid41},
			fakeCgroups{41: cgroupUser}, doctor.OK, []string{"41"}},
		{"HC-24_hc_inside_the_unit_fails_with_the_fix", map[string]string{cmdPgrepHC: pid41},
			fakeCgroups{41: cgroupFanind}, doctor.Fail, []string{"41", "fanind.service", "systemd-run --user", "restart"}},
		{"HC-24_one_of_two_hc_pids_inside_fails", map[string]string{cmdPgrepHC: "41\n42\n"},
			fakeCgroups{41: cgroupUser, 42: cgroupFanind}, doctor.Fail, []string{"42"}},
		{"HC-24_hc_not_found_warns", map[string]string{},
			fakeCgroups{}, doctor.Warn, []string{"hc", "not found"}},
		{"HC-24_unreadable_cgroup_file_is_an_error_not_ok", map[string]string{cmdPgrepHC: pid41},
			fakeCgroups{}, doctor.Fail, []string{"/proc/41/cgroup", "permission denied"}},
		{"HC-24_pid_not_a_number_fails", map[string]string{cmdPgrepHC: "x\n"},
			fakeCgroups{}, doctor.Fail, []string{"x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := hcRunner("hc 0.1.22\n")
			for k, v := range tc.pgrep {
				r.answers[k] = v
			}
			got := find(t, runCgroups(t, hcCfg(t, alphaOnHC), r, tc.cgroups), doctor.CheckServiceCgroup, "hc")
			if got.Status != tc.status {
				t.Errorf("service-cgroup hc = %s %q, want %s", got.Status, got.Detail, tc.status)
			}
			for _, s := range tc.want {
				if !strings.Contains(got.Detail, s) {
					t.Errorf("detail %q does not name %q", got.Detail, s)
				}
			}
		})
	}
	t.Run("HC-24_herdr_inside_the_unit_fails", func(t *testing.T) {
		r := healthy()
		r.answers[cmdPgrepHerdr] = "7\n"
		res := runCgroups(t, writeConfig(t, nil), r, fakeCgroups{7: cgroupFanind})
		got := find(t, res, doctor.CheckServiceCgroup, "herdr")
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, "fanind.service") {
			t.Errorf("herdr = %s %q, want FAIL naming fanind.service", got.Status, got.Detail)
		}
	})
	t.Run("HC-24_herdr_project_gets_no_hc_row", func(t *testing.T) {
		r := healthy()
		for _, res := range runCgroups(t, writeConfig(t, nil), r, fakeCgroups{}) {
			if res.Check == doctor.CheckServiceCgroup && res.Subject == "hc" {
				t.Errorf("unexpected hc row %v", res)
			}
		}
	})
}
