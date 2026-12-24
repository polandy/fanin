package doctor_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	addrA, addrB, addrC = "host-a.example.com", "host-b.example.com", "host-c.example.com"
	workdir             = "/srv/fanin"
	checkCmd            = "go version"
	sshProgram          = "ssh"
	partProbe           = "host-probe"
	partLogin           = "claude auth status"
	partDocker          = "'docker' 'info'"
	nameSearchPath      = "PATH"
	nameFaninPath       = "fanin_path"
)

// sshAnswers answers ssh calls by address and a part of the remote command line; everything else is the local fake.
type sshAnswers struct {
	*fakeRunner
	remote []remoteAnswer
}

type remoteAnswer struct {
	addr, part, out string
	err             error
}

func (s *sshAnswers) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) == 0 || cmd.Argv[0] != sshProgram {
		return s.fakeRunner.Run(ctx, cmd)
	}
	s.seen = append(s.seen, cmd)
	addr, line := cmd.Argv[len(cmd.Argv)-3], cmd.Argv[len(cmd.Argv)-1]
	for _, a := range s.remote {
		if a.addr == addr && strings.Contains(line, a.part) {
			return runtime.Result{Stdout: []byte(a.out)}, a.err
		}
	}
	return runtime.Result{}, errNotFound
}

func exit(code int, stderr string) error {
	return &runtime.ExitError{Argv: []string{sshProgram}, Code: code, StderrTail: stderr}
}

func probeAnswer(tunnel string, protocol int) string {
	return `{"version":"abc","protocol":` + strconv.Itoa(protocol) + `,"tunnel":"` + tunnel + `"}`
}

// healthyHost answers every doctor call on addr.
func healthyHost(addr string) []remoteAnswer {
	return []remoteAnswer{
		{addr: addr, part: partProbe, out: probeAnswer("ok", faninmcp.Protocol)},
		{addr: addr, part: "test -d"},
		{addr: addr, part: partLogin},
		{addr: addr, part: checkCmd, out: "go version go1.26 linux/amd64\nsecond line\n"},
		{addr: addr, part: partDocker},
		{addr: addr, part: "chromium"},
	}
}

// listHosts is a runner on which all of the hosts answer well; override wins over the healthy answers.
func listHosts(override ...remoteAnswer) *sshAnswers {
	r := hcRunner("hc 0.1.22\n")
	r.answers[cmdHCMachines] = `{"machines":[{"name":"host-a"},{"name":"host-b"},{"name":"host-c"}]}`
	s := &sshAnswers{fakeRunner: r, remote: override}
	for _, a := range []string{addrA, addrB, addrC} {
		s.remote = append(s.remote, healthyHost(a)...)
	}
	return s
}

const threeHostsYAML = `hosts:
  host-a:
    address: host-a.example.com
    fanin_path: /usr/local/bin/fanin
    workdir: /srv/fanin
    tunnel_port: 7421
    labels: [docker, browser, gpu]
  host-b:
    address: host-b.example.com
    fanin_path: /usr/local/bin/fanin
    workdir: /srv/fanin
    tunnel_port: 7422
  host-c:
    address: host-c.example.com
    fanin_path: /usr/local/bin/fanin
    workdir: /srv/fanin
    tunnel_port: 7423
`

const listedAlpha = "path: /r/alpha\nhosts: [host-a, host-b, host-c]\nforge: github\nbase: main\nmax_parallel: 1\n" +
	"worker_runtime: hc\nloop: fanin\n"

// listedCfg has alpha on three hosts; mirrors names the hosts whose mirror exists.
func listedCfg(t *testing.T, extra string, mirrors ...string) string {
	t.Helper()
	dir := writeConfig(t, func(f map[string]string) {
		f["hosts.yaml"] = threeHostsYAML
		f["projects/alpha.yaml"] = listedAlpha + extra
	})
	for _, h := range mirrors {
		if err := os.MkdirAll(filepath.Join(dir, "state", "mirrors", h, "alpha.git"), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func wantRow(t *testing.T, got doctor.Result, status doctor.Status, parts ...string) {
	t.Helper()
	if got.Status != status {
		t.Errorf("%s %s = %s %q, want %s", got.Check, got.Subject, got.Status, got.Detail, status)
	}
	for _, p := range parts {
		if !strings.Contains(got.Detail, p) {
			t.Errorf("%s %s detail %q lacks %q", got.Check, got.Subject, got.Detail, p)
		}
	}
}

// see SCENARIOS LD-16
func TestLD16HostToolchain(t *testing.T) {
	const check = "host_check: " + checkCmd + "\n"
	t.Run("LD-16_pass_fail_and_unreadable_are_three_rows", func(t *testing.T) {
		r := listHosts(
			remoteAnswer{addr: addrB, part: checkCmd, err: exit(127, "sh: go: not found\nmore\n")},
			remoteAnswer{addr: addrC, part: checkCmd, err: errors.New("garbled answer")},
		)
		res := run(t, listedCfg(t, check), r, env)
		wantRow(t, find(t, res, doctor.CheckHostToolchain, "alpha/host-a"), doctor.OK, "go1.26")
		wantRow(t, find(t, res, doctor.CheckHostToolchain, "alpha/host-b"), doctor.Fail, "alpha", "host-b", "sh: go: not found")
		wantRow(t, find(t, res, doctor.CheckHostToolchain, "alpha/host-c"), doctor.Fail, "alpha", "host-c", "garbled")
		if d := find(t, res, doctor.CheckHostToolchain, "alpha/host-a").Detail; strings.Contains(d, "second line") {
			t.Errorf("detail %q holds more than the first line", d)
		}
	})
	t.Run("LD-16_ssh_failure_and_timeout_fail", func(t *testing.T) {
		r := listHosts(
			remoteAnswer{addr: addrB, part: checkCmd, err: exit(255, "Connection refused")},
			remoteAnswer{addr: addrC, part: checkCmd, err: &runtime.TimeoutError{Argv: []string{sshProgram}, Timeout: time.Minute}},
		)
		res := run(t, listedCfg(t, check), r, env)
		wantRow(t, find(t, res, doctor.CheckHostToolchain, "alpha/host-b"), doctor.Fail, "Connection refused")
		wantRow(t, find(t, res, doctor.CheckHostToolchain, "alpha/host-c"), doctor.Fail, "host-c", "timed out")
	})
	t.Run("LD-16_runs_in_the_workdir_with_a_limit", func(t *testing.T) {
		r := listHosts()
		run(t, listedCfg(t, check), r, env)
		calls := 0
		for _, c := range r.seen {
			if line := c.Argv[len(c.Argv)-1]; c.Argv[0] == sshProgram && strings.Contains(line, checkCmd) {
				calls++
				if !strings.HasPrefix(line, "cd '"+workdir+"' && ") || c.Timeout != time.Minute {
					t.Errorf("call %q with limit %s", line, c.Timeout)
				}
			}
		}
		if calls != 3 {
			t.Errorf("host_check ran %d times over ssh, want once per host", calls)
		}
	})
	t.Run("LD-16_local_runs_in_the_project_path", func(t *testing.T) {
		r := healthy()
		r.answers["sh -c "+checkCmd] = "go version go1.26\n"
		dir := writeConfig(t, func(f map[string]string) {
			f["projects/alpha.yaml"] += "host_check: " + checkCmd + "\n"
		})
		wantRow(t, find(t, run(t, dir, r, env), doctor.CheckHostToolchain, "alpha/local"), doctor.OK, "go1.26")
		calls := 0
		for _, c := range r.seen {
			if strings.Join(c.Argv, " ") != "sh -c "+checkCmd {
				continue
			}
			calls++
			if c.Dir != "/r/alpha" || c.Timeout != time.Minute {
				t.Errorf("dir %q, limit %s", c.Dir, c.Timeout)
			}
		}
		if calls != 1 {
			t.Errorf("host_check ran %d times, want once", calls)
		}
	})
	t.Run("LD-16_a_pass_without_output", func(t *testing.T) {
		r := listHosts(remoteAnswer{addr: addrB, part: checkCmd})
		wantRow(t, find(t, run(t, listedCfg(t, check), r, env), doctor.CheckHostToolchain, "alpha/host-b"), doctor.OK, "without output")
	})
	t.Run("LD-16_no_host_check_skips", func(t *testing.T) {
		wantRow(t, find(t, run(t, listedCfg(t, ""), listHosts(), env), doctor.CheckHostToolchain, "alpha"), doctor.Skip, "host_check")
	})
}

// see SCENARIOS LD-16: a stated label whose check fails is a warning.
func TestLD16HostLabel(t *testing.T) {
	t.Run("LD-16_passing_checks", func(t *testing.T) {
		wantRow(t, find(t, run(t, listedCfg(t, ""), listHosts(), env), doctor.CheckHostLabel, "host-a"), doctor.OK, "docker", "browser")
	})
	t.Run("LD-16_failing_checks_warn", func(t *testing.T) {
		r := listHosts(
			remoteAnswer{addr: addrA, part: partDocker, err: exit(1, "daemon down")},
			remoteAnswer{addr: addrA, part: "chromium", err: exit(1, "")},
		)
		res := run(t, listedCfg(t, "needs: [docker]\n"), r, env)
		wantRow(t, find(t, res, doctor.CheckHostLabel, "host-a"), doctor.Warn, "docker", "browser")
	})
	t.Run("LD-16_an_unreachable_host_warns", func(t *testing.T) {
		r := listHosts(remoteAnswer{addr: addrA, part: partDocker, err: exit(255, "Connection refused")})
		wantRow(t, find(t, run(t, listedCfg(t, ""), r, env), doctor.CheckHostLabel, "host-a"), doctor.Warn, "not checked")
	})
	t.Run("LD-16_a_local_program_that_is_missing_fails_the_check", func(t *testing.T) {
		r := healthy()
		r.fails = map[string]error{"docker info": runtime.ErrProgramMissing}
		dir := writeConfig(t, func(f map[string]string) { f["fanin.yaml"] += "local_labels: [docker]\n" })
		wantRow(t, find(t, run(t, dir, r, env), doctor.CheckHostLabel, "local"), doctor.Warn, "docker is stated")
	})
	t.Run("LD-16_local_labels_and_unchecked_labels", func(t *testing.T) {
		dir := writeConfig(t, func(f map[string]string) { f["fanin.yaml"] += "local_labels: [gpu]\n" })
		wantRow(t, find(t, run(t, dir, healthy(), env), doctor.CheckHostLabel, "local"), doctor.Skip, "gpu")
	})
}

// see SCENARIOS RH-29
func TestRH29RemoteHostRow(t *testing.T) {
	all := []string{"host-a", "host-b", "host-c"}
	for _, tc := range []struct {
		name   string
		answer remoteAnswer
		want   []string
	}{
		{"RH-29_ssh", remoteAnswer{addr: addrA, part: partProbe, err: exit(255, "Permission denied")}, []string{"ssh", "Permission denied"}},
		{"RH-29_fanin_path", remoteAnswer{addr: addrA, part: partProbe, err: exit(127, "not found")}, []string{nameFaninPath}},
		{"RH-29_unreadable_answer", remoteAnswer{addr: addrA, part: partProbe, out: "nonsense"}, []string{nameFaninPath}},
		{"RH-29_no_version", remoteAnswer{addr: addrA, part: partProbe, out: `{"protocol":` + strconv.Itoa(faninmcp.Protocol) + `,"tunnel":"ok"}`}, []string{"unreadable", nameFaninPath}},
		{"RH-29_protocol", remoteAnswer{addr: addrA, part: partProbe, out: probeAnswer("ok", faninmcp.Protocol+1)}, []string{"protocol", "install"}},
		{"RH-29_no_protocol", remoteAnswer{addr: addrA, part: partProbe, out: probeAnswer("ok", 0)}, []string{"protocol"}},
		{"RH-29_tunnel", remoteAnswer{addr: addrA, part: partProbe, out: probeAnswer("down", faninmcp.Protocol)}, []string{"tunnel", "7421"}},
		{"RH-29_workdir", remoteAnswer{addr: addrA, part: "test -d", err: exit(1, "")}, []string{"workdir", "mkdir"}},
		{"RH-29_login", remoteAnswer{addr: addrA, part: partLogin, err: exit(1, "user@example.com")}, []string{"login", "claude auth login"}},
		{"RH-29_ssh_not_run", remoteAnswer{addr: addrA, part: partProbe, err: errors.New("fork failed")}, []string{"ssh not run", "fork failed"}},
		{"RH-29_login_over_a_broken_ssh", remoteAnswer{addr: addrA, part: partLogin, err: exit(255, "")}, []string{"login not checked"}},
		{"RH-29_no_claude", remoteAnswer{addr: addrA, part: partLogin, err: exit(127, "")}, []string{"claude", nameSearchPath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := find(t, run(t, listedCfg(t, "", all...), listHosts(tc.answer), env), doctor.CheckRemoteHost, "host-a")
			wantRow(t, got, doctor.Fail, tc.want...)
			if strings.Contains(got.Detail, "example.com\n") || strings.Contains(got.Detail, "user@") {
				t.Errorf("detail %q holds login output", got.Detail)
			}
		})
	}
	t.Run("RH-29_every_host_passes", func(t *testing.T) {
		res := run(t, listedCfg(t, "", all...), listHosts(), env)
		for _, h := range all {
			wantRow(t, find(t, res, doctor.CheckRemoteHost, h), doctor.OK)
		}
	})
	t.Run("RH-29_hc_does_not_list_the_host", func(t *testing.T) {
		r := listHosts()
		r.answers[cmdHCMachines] = `{"machines":[{"name":"host-a"}]}`
		wantRow(t, find(t, run(t, listedCfg(t, "", all...), r, env), doctor.CheckRemoteHost, "host-b"), doctor.Fail, "hc machine add host-b")
	})
	t.Run("RH-29_unreadable_mirror", func(t *testing.T) {
		dir := listedCfg(t, "", "host-b", "host-c")
		if err := os.WriteFile(filepath.Join(dir, "state", "mirrors", "host-a"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		wantRow(t, find(t, run(t, dir, listHosts(), env), doctor.CheckRemoteHost, "host-a"), doctor.Fail, "not read", "alpha")
	})
	t.Run("RH-29_missing_mirror", func(t *testing.T) {
		res := run(t, listedCfg(t, "", "host-a"), listHosts(), env)
		wantRow(t, find(t, res, doctor.CheckRemoteHost, "host-b"), doctor.Fail, "git clone --bare <origin url>", "mirrors/host-b/alpha.git")
	})
}

// see SCENARIOS HC-18: the hc row covers every host of the list.
func TestHC18EveryListedHost(t *testing.T) {
	r := listHosts()
	r.answers[cmdHCMachines] = `{"machines":[{"name":"host-a"},{"name":"host-c"}]}`
	res := run(t, listedCfg(t, ""), r, env)
	wantRow(t, find(t, res, doctor.CheckHC, "alpha/host-a"), doctor.OK, "host-a")
	wantRow(t, find(t, res, doctor.CheckHC, "alpha/host-b"), doctor.Fail, "hc machine add host-b")
	wantRow(t, find(t, res, doctor.CheckHC, "alpha/host-c"), doctor.OK, "host-c")
}
