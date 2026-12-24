package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// The checks of a project's hosts, by name.
const (
	// CheckRemoteHost checks that a remote worker host can take work (RH-29).
	CheckRemoteHost = "remote-host"
	// CheckHostToolchain runs a project's host_check on each of its hosts.
	CheckHostToolchain = "host-toolchain"
	// CheckHostLabel warns about a stated label whose check fails.
	CheckHostLabel = "host-label"
)

// HostCheckTimeout bounds a project's host_check on one host.
const HostCheckTimeout = 60 * time.Second

const (
	shell = "sh"
	// workdirScript succeeds for a writable directory.
	workdirScript = `test -d "$1" && test -w "$1"`
	// loginScript answers by its exit code only, so no account detail ever leaves the host.
	loginScript   = `claude auth status >/dev/null 2>&1`
	browserScript = `command -v chromium || command -v chromium-browser || command -v google-chrome`
	// exitNoProgram is the shell's exit code for a program that is not found.
	exitNoProgram = 127
)

// runnerOn is the runner that runs commands on host: this one's for local, ssh for a remote host.
func (d *doctor) runnerOn(host string) runtime.Runner {
	if host == config.HostLocal {
		return d.Runner
	}
	return sshexec.New(d.Runner, sshexec.Config{Name: host, Address: d.cfg.Hosts[host].Address})
}

// hostToolchain runs p's host_check on each of its hosts.
func (d *doctor) hostToolchain(ctx context.Context, p config.Project) {
	if p.HostCheck == "" {
		d.skip(CheckHostToolchain, p.Name, "no host_check in the project file")
		return
	}
	for _, host := range p.HostNames() {
		dir := p.Path
		if host != config.HostLocal {
			dir = d.cfg.Hosts[host].Workdir
		}
		res, err := d.runnerOn(host).Run(ctx, runtime.Cmd{Argv: []string{shell, "-c", p.HostCheck}, Dir: dir, Timeout: HostCheckTimeout})
		subject := p.Name + "/" + host
		if err != nil {
			d.add(CheckHostToolchain, subject, fmt.Errorf("host_check of project %s on host %s failed: %s; install the toolchain there",
				p.Name, host, failureLine(res, err)))
			continue
		}
		line := firstLine(string(res.Stdout))
		if line == "" {
			line = "passed without output"
		}
		d.add(CheckHostToolchain, subject, nil, d.scrub(line))
	}
}

// failureLine is the first output line of a failed command, or of the error when the command gave none.
func failureLine(res runtime.Result, err error) string {
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code != sshexec.ExitConnect {
		for _, out := range []string{string(res.Stdout), exit.StderrTail} {
			if line := firstLine(out); line != "" {
				return line
			}
		}
	}
	return firstLine(err.Error())
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// hostLabels checks the stated labels that have a check, one row per host that states labels.
func (d *doctor) hostLabels(ctx context.Context) {
	hosts := append([]string{config.HostLocal}, slices.Sorted(maps.Keys(d.cfg.Hosts))...)
	for _, host := range hosts {
		labels := d.cfg.HostLabels(host)
		if len(labels) == 0 || d.cfg.Hosts[host].Observe {
			continue
		}
		var checked, problems []string
		for _, c := range []struct {
			label, means string
			argv         []string
		}{
			{config.LabelDocker, "docker info does not exit 0", []string{"docker", "info"}},
			{config.LabelBrowser, "no chromium, chromium-browser or google-chrome is on PATH", []string{shell, "-c", browserScript}},
		} {
			if !slices.Contains(labels, c.label) {
				continue
			}
			checked = append(checked, c.label)
			_, err := d.runnerOn(host).Run(ctx, runtime.Cmd{Argv: c.argv, Timeout: CallTimeout})
			var exit *runtime.ExitError
			switch {
			case err == nil:
			case errors.Is(err, runtime.ErrProgramMissing) || errors.As(err, &exit) && exit.Code != sshexec.ExitConnect:
				problems = append(problems, fmt.Sprintf("%s is stated but %s", c.label, c.means))
			default:
				problems = append(problems, fmt.Sprintf("%s not checked: %s", c.label, firstLine(err.Error())))
			}
		}
		switch {
		case len(checked) == 0:
			d.skip(CheckHostLabel, host, "no built-in check for "+strings.Join(labels, ", "))
		case len(problems) > 0:
			d.warn(CheckHostLabel, host, strings.Join(problems, "; ")+"; fix it on the host or drop the label")
		default:
			d.add(CheckHostLabel, host, nil, strings.Join(checked, ", ")+" answer")
		}
	}
}

// remoteHosts records one row per remote worker host (RH-29).
func (d *doctor) remoteHosts(ctx context.Context) {
	projects := map[string][]config.Project{}
	for _, p := range d.cfg.Projects {
		for _, host := range p.RemoteHosts() {
			projects[host] = append(projects[host], p)
		}
	}
	for _, host := range slices.Sorted(maps.Keys(projects)) {
		problems := d.remoteProblems(ctx, d.cfg.Hosts[host], projects[host])
		if len(problems) > 0 {
			d.add(CheckRemoteHost, host, errors.New(strings.Join(problems, "; ")))
			continue
		}
		d.add(CheckRemoteHost, host, nil, "ssh, protocol, tunnel, workdir, hc, login and mirrors answer")
	}
}

// remoteProblems lists what stops h from running workers, each with its fix; after a failed ssh nothing else is asked.
func (d *doctor) remoteProblems(ctx context.Context, h config.Host, projects []config.Project) []string {
	r := d.runnerOn(h.Name)
	problems, reached := d.probeHost(ctx, r, h)
	if !reached {
		return problems
	}
	if _, err := r.Run(ctx, runtime.Cmd{Argv: []string{shell, "-c", workdirScript, shell, h.Workdir}, Timeout: CallTimeout}); err != nil {
		problems = append(problems, fmt.Sprintf("workdir %s is no writable directory (%s); run ssh %s mkdir -p -m 700 %s",
			h.Workdir, firstLine(err.Error()), h.Address, h.Workdir))
	}
	if err := d.hcKnows(ctx, h.Name); err != nil {
		problems = append(problems, err.Error())
	}
	if p := loginProblem(ctx, r); p != "" {
		problems = append(problems, p)
	}
	state := d.cfg.StateDir()
	for _, p := range projects {
		dir := mirror.Path(state, h, p.Name)
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("%v: project %s has no mirror at %s; run `git clone --bare <origin url> %s` once",
				mirror.ErrNoMirror, p.Name, dir, dir))
		} else if err != nil {
			problems = append(problems, fmt.Sprintf("mirror of project %s not read: %v; fix its permissions", p.Name, err))
		}
	}
	return problems
}

// probeHost runs the health probe once; reached is false when ssh itself did not get through.
func (d *doctor) probeHost(ctx context.Context, r runtime.Runner, h config.Host) (problems []string, reached bool) {
	url := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(h.TunnelPort))
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{h.FaninPath, hosthealth.Command, "--" + hosthealth.FlagURL, url}, Timeout: CallTimeout})
	var exit *runtime.ExitError
	switch {
	case errors.Is(err, sshexec.ErrHostUnreachable) || errors.Is(err, runtime.ErrTimeout):
		return []string{fmt.Sprintf("ssh failed: %v; check that ssh -o BatchMode=yes %s true succeeds", err, h.Address)}, false
	case errors.As(err, &exit):
		return []string{fmt.Sprintf("fanin_path %s did not run %s: %s; install fanind's fanin build there",
			h.FaninPath, hosthealth.Command, failureLine(res, err))}, true
	case err != nil:
		return []string{fmt.Sprintf("ssh not run: %v; check ssh on this host", err)}, false
	}
	var a hosthealth.Answer
	err = json.Unmarshal(res.Stdout, &a)
	if err == nil && a.Version == "" {
		err = hosthealth.ErrAnswer
	}
	if err != nil {
		return []string{fmt.Sprintf("unreadable probe answer: %v; check that fanin_path %s is a fanin CLI", err, h.FaninPath)}, true
	}
	if a.Protocol < faninmcp.MinProtocol || a.Protocol > faninmcp.Protocol {
		problems = append(problems, fmt.Sprintf("fanin speaks protocol %d, served are %d to %d; install fanind's build at %s",
			a.Protocol, faninmcp.MinProtocol, faninmcp.Protocol, h.FaninPath))
	}
	if a.Tunnel != hosthealth.TunnelOK {
		problems = append(problems, fmt.Sprintf("the tunnel did not answer (%s); check that fanind runs and tunnel_port %d is free on the host",
			a.Error, h.TunnelPort))
	}
	return problems, true
}

// loginProblem asks whether the worker's claude login exists, without reading any of it.
func loginProblem(ctx context.Context, r runtime.Runner) string {
	_, err := r.Run(ctx, runtime.Cmd{Argv: []string{shell, "-c", loginScript}, Timeout: CallTimeout})
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &exit) && exit.Code == exitNoProgram:
		return "claude is not on the PATH of the host's ssh shell; install it there"
	case errors.As(err, &exit) && exit.Code != sshexec.ExitConnect:
		return "no worker login; run claude auth login on the host"
	default:
		return "worker login not checked: the ssh call failed; check the host's ssh access"
	}
}
