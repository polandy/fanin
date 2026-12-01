package doctor_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/doctor"
)

const (
	cmdHCVersion  = "hc --version"
	cmdHCMachines = "hc machine ls --json"
	hcHost        = "host-a"
	hcHostsYAML   = "hosts:\n  " + hcHost + ":\n    address: host-a.example.com\n"
	alphaOnHC     = alphaBase + "worker_runtime: hc\n"
)

func hcCfg(t *testing.T, alpha string) string {
	t.Helper()
	return writeConfig(t, func(f map[string]string) {
		f["hosts.yaml"] = hcHostsYAML
		f["projects/alpha.yaml"] = alpha
	})
}

func hcRunner(version string) *fakeRunner {
	r := healthy()
	r.answers[cmdHCVersion] = version
	r.answers[cmdHCMachines] = `{"machines":[{"name":"host-a"}]}`
	return r
}

// TestDoctorHC covers SCENARIOS HC-18: a project on hc needs hc 0.1.22 or newer and a host hc can reach.
func TestDoctorHC(t *testing.T) {
	remote := strings.Replace(alphaOnHC, "host: local", "host: "+hcHost, 1)
	for _, tc := range []struct {
		name   string
		alpha  string
		runner *fakeRunner
		status doctor.Status
		want   []string
	}{
		{"HC-18_local_project_on_a_new_enough_hc", alphaOnHC, hcRunner("hc 0.1.22\n"), doctor.OK, []string{"0.1.22"}},
		{"HC-18_newer_minor_is_ok", alphaOnHC, hcRunner("hc 0.2.0\n"), doctor.OK, []string{"0.2.0"}},
		{"HC-18_old_hc_fails", alphaOnHC, hcRunner("hc 0.1.9\n"), doctor.Fail, []string{"0.1.9", "0.1.22", "hc update"}},
		{"HC-18_unreadable_version_fails", alphaOnHC, hcRunner("hc nightly\n"), doctor.Fail, []string{"nightly"}},
		{"HC-18_remote_host_listed", remote, hcRunner("hc 0.1.22\n"), doctor.OK, []string{hcHost}},
		{"HC-18_remote_host_not_listed", remote, func() *fakeRunner {
			r := hcRunner("hc 0.1.22\n")
			r.answers[cmdHCMachines] = `{"machines":[{"name":"host-b"}]}`
			return r
		}(), doctor.Fail, []string{hcHost, "hc machine add " + hcHost}},
		{"HC-18_machine_list_unreadable_fails", remote, func() *fakeRunner {
			r := hcRunner("hc 0.1.22\n")
			r.answers[cmdHCMachines] = "not json"
			return r
		}(), doctor.Fail, []string{hcHost}},
		{"HC-18_hc_missing_fails", alphaOnHC, func() *fakeRunner {
			r := hcRunner("")
			r.fails = map[string]error{cmdHCVersion: errors.New("hc: not found")}
			return r
		}(), doctor.Fail, []string{"not found", "install hc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := find(t, run(t, hcCfg(t, tc.alpha), tc.runner, env), doctor.CheckHC, projAlpha)
			if got.Status != tc.status {
				t.Errorf("hc = %s %q, want %s", got.Status, got.Detail, tc.status)
			}
			for _, s := range tc.want {
				if !strings.Contains(got.Detail, s) {
					t.Errorf("detail %q does not name %q", got.Detail, s)
				}
			}
		})
	}
	t.Run("HC-18_herdr_project_gets_no_hc_row", func(t *testing.T) {
		r := healthy()
		for _, res := range run(t, hcCfg(t, alphaBase), r, env) {
			if res.Check == doctor.CheckHC {
				t.Errorf("unexpected hc row %+v", res)
			}
		}
		for _, c := range r.seen {
			if c.Argv[0] == "hc" {
				t.Errorf("hc called: %v", c.Argv)
			}
		}
	})
}
