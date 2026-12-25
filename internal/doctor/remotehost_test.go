package doctor_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	rhBuild     = "abc"
	partSSH     = "'true'"
	partTools   = "for t in git claude"
	partClone   = "rev-parse"
	partDisk    = "df"
	gibInKiB    = 1024 * 1024
	rhHostRows  = 7
	wordInstall = "install"
	garbled     = "nonsense"
	hcOnlyA     = `{"machines":[{"name":"host-a"}]}`
)

// dfAnswer is df -Pk output with free KiB available.
func dfAnswer(free int) string {
	return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 900000000 1000 " + strconv.Itoa(free) + " 1% /srv\n"
}

// rhHosts is listHosts with the answers of the health rows; override wins.
func rhHosts(override ...remoteAnswer) *sshAnswers {
	r := listHosts(override...)
	for _, a := range []string{addrA, addrB, addrC} {
		r.remote = append(r.remote,
			remoteAnswer{addr: a, part: partSSH},
			remoteAnswer{addr: a, part: partTools},
			remoteAnswer{addr: a, part: partClone},
			remoteAnswer{addr: a, part: partDisk, out: dfAnswer(100 * gibInKiB)},
		)
	}
	return r
}

func runRH(t *testing.T, dir string, r runtime.Runner) []doctor.Result {
	t.Helper()
	return doctor.Run(context.Background(), doctor.Deps{ConfigDir: dir, Runner: r, Getenv: env, Cgroups: fakeCgroups{7: cgroupUser},
		FindInPath: func(name, _ string) (string, error) { return "/unit/bin/" + name, nil }, Version: rhBuild})
}

// see SCENARIOS RH-29: a healthy host has one ok row per health check.
func TestRH29HostRowsOK(t *testing.T) {
	res := runRH(t, listedCfg(t, "", hcHost, "host-b", "host-c"), rhHosts())
	for _, c := range []string{doctor.CheckHostSSH, doctor.CheckHostHC, doctor.CheckHostFanin, doctor.CheckHostTools,
		doctor.CheckHostTunnel, doctor.CheckHostDisk} {
		wantRow(t, find(t, res, c, hcHost), doctor.OK)
	}
	wantRow(t, find(t, res, doctor.CheckHostClone, "host-a/alpha"), doctor.OK, "origin/main")
	n := 0
	for _, r := range res {
		switch r.Check {
		case doctor.CheckHostSSH, doctor.CheckHostHC, doctor.CheckHostFanin, doctor.CheckHostTools, doctor.CheckHostClone,
			doctor.CheckHostTunnel, doctor.CheckHostDisk:
			n++
			if r.Status != doctor.OK {
				t.Errorf("%s %s = %s %q", r.Check, r.Subject, r.Status, r.Detail)
			}
		}
	}
	if n != 3*rhHostRows {
		t.Errorf("%d host rows, want %d", n, 3*rhHostRows)
	}
}

// see SCENARIOS RH-29: each health row fails with what is wrong and the fix.
func TestRH29HostRowsFail(t *testing.T) {
	for _, tc := range []struct {
		name, check, subject string
		answer               remoteAnswer
		hc                   string
		want                 []string
	}{
		{"RH-29_host-ssh", doctor.CheckHostSSH, hcHost, remoteAnswer{addr: addrA, part: partSSH, err: exit(255, "Permission denied")},
			"", []string{sshProgram, "Permission denied", "BatchMode"}},
		{"RH-29_host-ssh_timeout", doctor.CheckHostSSH, hcHost,
			remoteAnswer{addr: addrA, part: partSSH, err: &runtime.TimeoutError{Argv: []string{sshProgram}, Timeout: time.Second}},
			"", []string{sshProgram, "timed out"}},
		{"RH-29_host-ssh_not_run", doctor.CheckHostSSH, hcHost, remoteAnswer{addr: addrA, part: partSSH, err: errors.New("fork failed")},
			"", []string{"fork failed"}},
		{"RH-29_host-hc_unknown", doctor.CheckHostHC, "host-b", remoteAnswer{}, hcOnlyA,
			[]string{"hc machine add host-b"}},
		{"RH-29_host-hc_offline", doctor.CheckHostHC, hcHost, remoteAnswer{}, `{"machines":[{"name":"host-a","online":false}]}`,
			[]string{"offline", "hc machine ls"}},
		{"RH-29_host-fanin_missing", doctor.CheckHostFanin, hcHost, remoteAnswer{addr: addrA, part: partProbe, err: exit(127, "not found")},
			"", []string{nameFaninPath, "/usr/local/bin/fanin", wordInstall}},
		{"RH-29_host-fanin_unreadable", doctor.CheckHostFanin, hcHost, remoteAnswer{addr: addrA, part: partProbe, out: garbled},
			"", []string{nameFaninPath}},
		{"RH-29_host-fanin_version_mismatch", doctor.CheckHostFanin, hcHost,
			remoteAnswer{addr: addrA, part: partProbe, out: `{"version":"old","protocol":` + strconv.Itoa(faninmcp.Protocol) + `,"tunnel":"ok"}`},
			"", []string{"old", rhBuild, wordInstall, "/usr/local/bin/fanin"}},
		{"RH-29_host-tools_git", doctor.CheckHostTools, hcHost, remoteAnswer{addr: addrA, part: partTools, out: "git\n"},
			"", []string{"git", nameSearchPath, wordInstall}},
		{"RH-29_host-tools_claude", doctor.CheckHostTools, hcHost, remoteAnswer{addr: addrA, part: partTools, out: "claude\n"},
			"", []string{"claude", nameSearchPath}},
		{"RH-29_host-tools_ssh_error", doctor.CheckHostTools, hcHost, remoteAnswer{addr: addrA, part: partTools, err: exit(1, "boom")},
			"", []string{"not checked", "boom"}},
		{"RH-29_host-clone_no_origin_ref", doctor.CheckHostClone, "host-a/alpha", remoteAnswer{addr: addrA, part: partClone, err: exit(1, "")},
			"", []string{"/r/alpha", "refs/remotes/origin/main", "git clone"}},
		{"RH-29_host-tunnel_down", doctor.CheckHostTunnel, hcHost, remoteAnswer{addr: addrA, part: partProbe, out: probeAnswer("down", faninmcp.Protocol)},
			"", []string{"tunnel", "7421", "fanind"}},
		{"RH-29_host-disk_low", doctor.CheckHostDisk, hcHost, remoteAnswer{addr: addrA, part: partDisk, out: dfAnswer(gibInKiB)},
			"", []string{workdir, "free", "GiB", "free space"}},
		{"RH-29_host-disk_unreadable", doctor.CheckHostDisk, hcHost, remoteAnswer{addr: addrA, part: partDisk, out: garbled},
			"", []string{workdir, "df"}},
		{"RH-29_host-disk_error", doctor.CheckHostDisk, hcHost, remoteAnswer{addr: addrA, part: partDisk, err: exit(1, "no such dir")},
			"", []string{workdir, "no such dir"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rhHosts()
			if tc.answer.part != "" {
				r = rhHosts(tc.answer)
			}
			if tc.hc != "" {
				r.answers[cmdHCMachines] = tc.hc
			}
			wantRow(t, find(t, runRH(t, listedCfg(t, "", hcHost, "host-b", "host-c"), r), tc.check, tc.subject), doctor.Fail, tc.want...)
		})
	}
}

// see SCENARIOS RH-29: an unreachable host fails host-ssh and its dependent rows say they were skipped because of it.
func TestRH29UnreachableHostSkipsTheDependentRows(t *testing.T) {
	r := rhHosts(remoteAnswer{addr: addrA, part: partSSH, err: exit(sshexec.ExitConnect, "Connection refused")})
	res := runRH(t, listedCfg(t, "", hcHost, "host-b", "host-c"), r)
	wantRow(t, find(t, res, doctor.CheckHostSSH, hcHost), doctor.Fail, "Connection refused")
	for _, c := range []string{doctor.CheckHostFanin, doctor.CheckHostTools, doctor.CheckHostTunnel, doctor.CheckHostDisk} {
		wantRow(t, find(t, res, c, hcHost), doctor.Skip, "skipped", doctor.CheckHostSSH)
	}
	wantRow(t, find(t, res, doctor.CheckHostClone, "host-a/alpha"), doctor.Skip, "skipped", doctor.CheckHostSSH)
	wantRow(t, find(t, res, doctor.CheckHostSSH, "host-b"), doctor.OK)
}

// see SCENARIOS RH-29: a fanin that did not run leaves the tunnel row skipped.
func TestRH29NoFaninSkipsTheTunnelRow(t *testing.T) {
	r := rhHosts(remoteAnswer{addr: addrA, part: partProbe, err: exit(127, "not found")})
	res := runRH(t, listedCfg(t, "", hcHost, "host-b", "host-c"), r)
	wantRow(t, find(t, res, doctor.CheckHostFanin, hcHost), doctor.Fail)
	wantRow(t, find(t, res, doctor.CheckHostTunnel, hcHost), doctor.Skip, doctor.CheckHostFanin)
}

// see SCENARIOS RH-29: a host no loop: fanin project lists gets no row.
func TestRH29NoRowsWithoutAListedHost(t *testing.T) {
	res := runRH(t, writeConfig(t, func(map[string]string) {}), healthy())
	wantRow(t, find(t, res, doctor.CheckConfig, ""), doctor.OK)
	for _, r := range res {
		if r.Check == doctor.CheckHostSSH {
			t.Errorf("unexpected %s row %q", r.Check, r.Subject)
		}
	}
}

// see SCENARIOS RH-29: host-hc fails closed on an hc that does not answer or answers no list.
func TestRH29HostHCFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  error
		out   string
		wants []string
	}{
		{"RH-29_host-hc_call_fails", errors.New("hc broke"), "", []string{"not read", "hc broke", "hc machine ls"}},
		{"RH-29_host-hc_not_json", nil, garbled, []string{"no machine list", "hc machine ls --json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rhHosts()
			if tc.fail != nil {
				r.fails = map[string]error{cmdHCMachines: tc.fail}
			} else {
				r.answers[cmdHCMachines] = tc.out
			}
			res := runRH(t, listedCfg(t, "", "host-a", "host-b", "host-c"), r)
			wantRow(t, find(t, res, doctor.CheckHostHC, hcHost), doctor.Fail, tc.wants...)
			wantRow(t, find(t, res, doctor.CheckHostSSH, hcHost), doctor.OK)
		})
	}
}

// see SCENARIOS RH-29: an hc that lists the host online is ok.
func TestRH29HostHCOnline(t *testing.T) {
	r := rhHosts()
	r.answers[cmdHCMachines] = `{"machines":[{"name":"host-a","online":true},{"name":"host-b"},{"name":"host-c"}]}`
	wantRow(t, find(t, runRH(t, listedCfg(t, "", "host-a", "host-b", "host-c"), r), doctor.CheckHostHC, hcHost), doctor.OK)
}

// see SCENARIOS RH-29: without Deps.Version, as fanin doctor runs, the host's build is compared with this binary's.
func TestRH29HostFaninUsesTheBinaryBuild(t *testing.T) {
	build := hosthealth.BuildVersion()
	answer := func(v string) remoteAnswer {
		return remoteAnswer{addr: addrA, part: partProbe, out: `{"version":"` + v + `","protocol":` + strconv.Itoa(faninmcp.Protocol) + `,"tunnel":"ok"}`}
	}
	run := func(v string) []doctor.Result {
		return doctor.Run(context.Background(), doctor.Deps{ConfigDir: listedCfg(t, "", "host-a", "host-b", "host-c"), Runner: rhHosts(answer(v)),
			Getenv: env, Cgroups: fakeCgroups{7: cgroupUser}, FindInPath: func(name, _ string) (string, error) { return "/unit/bin/" + name, nil }})
	}
	wantRow(t, find(t, run(build), doctor.CheckHostFanin, hcHost), doctor.OK, build)
	wantRow(t, find(t, run(build+"-other"), doctor.CheckHostFanin, hcHost), doctor.Fail, build+"-other", build)
}
