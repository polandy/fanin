package doctor_test

import (
	"context"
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

const (
	cmdUnitEnv = "systemctl show " + doctor.Unit
	toolClaude = "claude"
	toolGit    = "git"
	shellBin   = "/opt/shell/bin"
	unitBin    = "/run/current-system/sw/bin"
)

// pathFinder resolves a program in the dirs of a PATH from a fixed table of dir -> programs.
func pathFinder(table map[string][]string) func(name, path string) (string, error) {
	return func(name, path string) (string, error) {
		for _, dir := range strings.Split(path, ":") {
			for _, n := range table[dir] {
				if n == name {
					return dir + "/" + name, nil
				}
			}
		}
		return "", errors.New("not found")
	}
}

func daemonPathRun(t *testing.T, r *fakeRunner, table map[string][]string, shellPath string) []doctor.Result {
	t.Helper()
	getenv := func(n string) string {
		if n == "PATH" {
			return shellPath
		}
		return env(n)
	}
	return doctor.Run(context.Background(), doctor.Deps{ConfigDir: hcCfg(t, alphaOnHC), Runner: r, Getenv: getenv,
		FindInPath: pathFinder(table)})
}

// TestDoctorDaemonPath covers SCENARIOS HC-18: tools are resolved with the PATH of the fanind unit, not the shell's.
func TestDoctorDaemonPath(t *testing.T) {
	all := []string{"hc", "gh", toolGit, toolClaude}
	shellPath := shellBin + ":" + unitBin
	t.Run("HC-18_hc_missing_from_the_unit_path_fails_naming_the_directory", func(t *testing.T) {
		r := hcRunner("hc 0.1.22\n")
		r.answers[cmdUnitEnv] = "Environment=LANG=C PATH=" + unitBin + "\n"
		res := daemonPathRun(t, r, map[string][]string{shellBin: {"hc"}, unitBin: {"gh", toolGit, toolClaude}}, shellPath)
		got := find(t, res, doctor.CheckHC, projAlpha)
		if got.Status != doctor.Fail {
			t.Fatalf("hc = %s %q, want FAIL", got.Status, got.Detail)
		}
		for _, s := range []string{shellBin, "unit " + doctor.Unit, "PATH"} {
			if !strings.Contains(got.Detail, s) {
				t.Errorf("detail %q does not name %q", got.Detail, s)
			}
		}
	})
	t.Run("HC-18_every_tool_on_the_unit_path_is_ok", func(t *testing.T) {
		r := hcRunner("hc 0.1.22\n")
		r.answers[cmdUnitEnv] = "Environment=PATH=" + unitBin + "\n"
		res := daemonPathRun(t, r, map[string][]string{unitBin: all}, shellPath)
		if got := find(t, res, doctor.CheckHC, projAlpha); got.Status != doctor.OK {
			t.Errorf("hc = %s %q", got.Status, got.Detail)
		}
		for _, tool := range []string{"gh", toolGit, toolClaude} {
			if got := find(t, res, doctor.CheckDaemonPath, tool); got.Status != doctor.OK {
				t.Errorf("%s = %s %q", tool, got.Status, got.Detail)
			}
		}
	})
	t.Run("HC-18_other_tool_missing_from_the_unit_path_fails", func(t *testing.T) {
		r := hcRunner("hc 0.1.22\n")
		r.answers[cmdUnitEnv] = "Environment=PATH=" + unitBin + "\n"
		res := daemonPathRun(t, r, map[string][]string{unitBin: {"hc", toolGit, toolClaude}, shellBin: {"gh"}}, shellPath)
		got := find(t, res, doctor.CheckDaemonPath, "gh")
		if got.Status != doctor.Fail || !strings.Contains(got.Detail, shellBin) {
			t.Errorf("gh = %s %q, want FAIL naming %s", got.Status, got.Detail, shellBin)
		}
	})
	t.Run("HC-18_unit_without_a_path_is_skipped_not_judged_by_the_shell", func(t *testing.T) {
		r := hcRunner("hc 0.1.22\n")
		r.answers[cmdUnitEnv] = "Environment=LANG=C\n"
		res := daemonPathRun(t, r, map[string][]string{shellBin: all}, shellPath)
		got := find(t, res, doctor.CheckDaemonPath, "hc")
		if got.Status != doctor.Skip {
			t.Errorf("daemon-path = %s %q, want skip", got.Status, got.Detail)
		}
	})
	t.Run("HC-18_unreadable_unit_environment_is_a_skip_with_the_error", func(t *testing.T) {
		r := hcRunner("hc 0.1.22\n")
		r.fails = map[string]error{cmdUnitEnv: errors.New("no systemd")}
		res := daemonPathRun(t, r, map[string][]string{shellBin: all}, shellPath)
		got := find(t, res, doctor.CheckDaemonPath, "hc")
		if got.Status != doctor.Skip || !strings.Contains(got.Detail, "no systemd") {
			t.Errorf("daemon-path = %s %q, want skip naming the error", got.Status, got.Detail)
		}
	})
}
