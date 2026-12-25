package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/runtime"
)

// The health rows of a remote worker host, one set per host a loop: fanin project lists (RH-29).
const (
	// CheckHostSSH checks that a BatchMode ssh call answers within the limit.
	CheckHostSSH = "host-ssh"
	// CheckHostHC checks that hc knows the host and does not list it offline.
	CheckHostHC = "host-hc"
	// CheckHostFanin checks that fanin_path runs and is fanind's own build.
	CheckHostFanin = "host-fanin"
	// CheckHostTools checks that git and claude are on the PATH of the host's ssh shell.
	CheckHostTools = "host-tools"
	// CheckHostClone checks, per project, that its path on the host is a clone with the base branch's origin ref.
	CheckHostClone = "host-clone"
	// CheckHostTunnel checks the reverse tunnel through the host's own probe.
	CheckHostTunnel = "host-tunnel"
	// CheckHostDisk checks the free space of the host's workdir.
	CheckHostDisk = "host-disk"
)

// HostDiskMinFree is the free space a host's workdir needs, in KiB (5 GiB).
const HostDiskMinFree = 5 * 1024 * 1024

const (
	kibPerGiB = 1024 * 1024
	// toolsScript prints each of git and claude that the PATH lacks and exits 0.
	toolsScript = `for t in git claude; do command -v "$t" >/dev/null 2>&1 || echo "$t"; done`
	// dfAvailableField is the column of df -P that holds the available KiB.
	dfAvailableField = 3
	// dfMinFields is the fields of the df -P data line.
	dfMinFields = 4
	loopbackIP  = "127.0.0.1"
	urlScheme   = "http://"
)

// skipBecause is the detail of a row that could not run since the row cause failed.
func skipBecause(cause string) string { return "skipped: " + cause + " failed; fix that row first" }

// hostRows records the health rows of every remote host a loop: fanin project lists (RH-29).
func (d *doctor) hostRows(ctx context.Context) {
	projects := map[string][]config.Project{}
	for _, p := range d.cfg.Projects {
		for _, host := range p.RemoteHosts() {
			projects[host] = append(projects[host], p)
		}
	}
	for _, host := range slices.Sorted(maps.Keys(projects)) {
		d.hostRowsOf(ctx, d.cfg.Hosts[host], projects[host])
	}
}

// hostRowsOf records the rows of one host; after a failed ssh the rows that need it are skipped.
func (d *doctor) hostRowsOf(ctx context.Context, h config.Host, projects []config.Project) {
	r := d.runnerOn(h.Name)
	d.hostHC(ctx, h.Name)
	if err := d.hostSSH(ctx, r, h); err != nil {
		d.add(CheckHostSSH, h.Name, err)
		for _, c := range []string{CheckHostFanin, CheckHostTools, CheckHostTunnel, CheckHostDisk} {
			d.skip(c, h.Name, skipBecause(CheckHostSSH))
		}
		for _, p := range projects {
			d.skip(CheckHostClone, h.Name+"/"+p.Name, skipBecause(CheckHostSSH))
		}
		return
	}
	d.add(CheckHostSSH, h.Name, nil, "ssh "+h.Address+" answers")
	ans, err := d.hostProbe(ctx, r, h)
	d.add(CheckHostFanin, h.Name, d.faninProblem(h, ans, err), "fanin "+ans.Version+" is fanind's build")
	switch {
	case err != nil:
		d.skip(CheckHostTunnel, h.Name, skipBecause(CheckHostFanin))
	case ans.Tunnel != hosthealth.TunnelOK:
		d.add(CheckHostTunnel, h.Name, fmt.Errorf("the tunnel did not answer (%s); check that fanind runs and tunnel_port %d is free on the host",
			ans.Error, h.TunnelPort))
	default:
		d.add(CheckHostTunnel, h.Name, nil, "tunnel port "+strconv.Itoa(h.TunnelPort)+" answers")
	}
	d.hostTools(ctx, r, h)
	for _, p := range projects {
		d.hostClone(ctx, r, h, p)
	}
	d.hostDisk(ctx, r, h)
}

// hostSSH runs a no-op over BatchMode ssh; a failure says whether ssh was refused, timed out or did not run.
func (d *doctor) hostSSH(ctx context.Context, r runtime.Runner, h config.Host) error {
	_, err := r.Run(ctx, runtime.Cmd{Argv: []string{"true"}, Timeout: CallTimeout})
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, runtime.ErrTimeout):
		return fmt.Errorf("ssh to %s timed out after %s; check the network and that ssh -o BatchMode=yes %s true succeeds", h.Address, CallTimeout, h.Address)
	case errors.As(err, &exit):
		return fmt.Errorf("ssh to %s failed: %s; check that ssh -o BatchMode=yes %s true succeeds without a prompt", h.Address, failureLine(runtime.Result{}, err), h.Address)
	default:
		return fmt.Errorf("ssh not run: %w; check ssh on this host", err)
	}
}

// hcMachineState is one entry of hc machine ls --json; an absent online is not a verdict.
type hcMachineState struct {
	Name   string `json:"name"`
	Online *bool  `json:"online"`
}

// hostHC checks that hc lists the host and does not report it offline.
func (d *doctor) hostHC(ctx context.Context, host string) {
	out, err := d.run(ctx, nil, hcProgram, "machine", "ls", "--json")
	if err != nil {
		d.add(CheckHostHC, host, fmt.Errorf("hc machines not read for host %s: %w; check hc machine ls", host, err))
		return
	}
	var ls struct {
		Machines []hcMachineState `json:"machines"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		d.add(CheckHostHC, host, fmt.Errorf("hc machine ls answered no machine list for host %s: %w; check hc machine ls --json", host, err))
		return
	}
	i := slices.IndexFunc(ls.Machines, func(m hcMachineState) bool { return m.Name == host })
	switch {
	case i < 0:
		d.add(CheckHostHC, host, fmt.Errorf("hc does not know host %s; run hc machine add %s", host, host))
	case ls.Machines[i].Online != nil && !*ls.Machines[i].Online:
		d.add(CheckHostHC, host, fmt.Errorf("hc lists host %s offline; check hc machine ls and bring the machine online", host))
	default:
		d.add(CheckHostHC, host, nil, "hc knows host "+host)
	}
}

// hostProbe runs the host's own health probe and reads its answer.
func (d *doctor) hostProbe(ctx context.Context, r runtime.Runner, h config.Host) (hosthealth.Answer, error) {
	var a hosthealth.Answer
	url := urlScheme + net.JoinHostPort(loopbackIP, strconv.Itoa(h.TunnelPort))
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{h.FaninPath, hosthealth.Command, "--" + hosthealth.FlagURL, url}, Timeout: CallTimeout})
	if err != nil {
		return a, fmt.Errorf("fanin_path %s did not run %s: %s; install fanind's fanin build there", h.FaninPath, hosthealth.Command, failureLine(res, err))
	}
	if err := json.Unmarshal(res.Stdout, &a); err != nil || a.Version == "" {
		return a, fmt.Errorf("unreadable probe answer from fanin_path %s: %w; check that it is a fanin CLI", h.FaninPath,
			errors.Join(err, hosthealth.ErrAnswer))
	}
	return a, nil
}

// faninProblem is nil when the host's fanin is fanind's build, else what is wrong and the fix.
func (d *doctor) faninProblem(h config.Host, a hosthealth.Answer, err error) error {
	switch {
	case err != nil:
		return err
	case a.Version != d.build():
		return fmt.Errorf("fanin at %s is build %s, fanind's is %s; install fanind's build at %s", h.FaninPath, a.Version, d.build(), h.FaninPath)
	}
	return nil
}

// build is fanind's build as the probe compares it.
func (d *doctor) build() string {
	if d.Version != "" {
		return d.Version
	}
	return hosthealth.BuildVersion()
}

// hostTools checks that git and claude are on the PATH of the host's ssh shell.
func (d *doctor) hostTools(ctx context.Context, r runtime.Runner, h config.Host) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{shell, "-c", toolsScript}, Timeout: CallTimeout})
	switch {
	case err != nil:
		d.add(CheckHostTools, h.Name, fmt.Errorf("git and claude not checked: %s; check the host's ssh access", failureLine(res, err)))
	case strings.TrimSpace(string(res.Stdout)) != "":
		missing := strings.Fields(string(res.Stdout))
		d.add(CheckHostTools, h.Name, fmt.Errorf("%s not on the PATH of the host's ssh shell; install it there", strings.Join(missing, " and ")))
	default:
		d.add(CheckHostTools, h.Name, nil, "git and claude are on the PATH")
	}
}

// hostClone checks that p's path on the host is a git clone that has the origin ref of its base branch.
func (d *doctor) hostClone(ctx context.Context, r runtime.Runner, h config.Host, p config.Project) {
	path, ref := p.OnHost(h.Name).Path, "refs/remotes/origin/"+p.Base
	subject := h.Name + "/" + p.Name
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"git", "-C", path, "rev-parse", "--verify", "--quiet", ref}, Timeout: CallTimeout})
	if err != nil {
		d.add(CheckHostClone, subject, fmt.Errorf("%s on host %s is no git clone with %s (%s); run git clone <origin url> %s there and git fetch origin",
			path, h.Name, ref, failureLine(res, err), path))
		return
	}
	d.add(CheckHostClone, subject, nil, path+" has origin/"+p.Base)
}

// hostDisk checks that the host's workdir has HostDiskMinFree free.
func (d *doctor) hostDisk(ctx context.Context, r runtime.Runner, h config.Host) {
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{"df", "-Pk", h.Workdir}, Timeout: CallTimeout})
	if err != nil {
		d.add(CheckHostDisk, h.Name, fmt.Errorf("free space of %s not read: %s; check that the workdir exists", h.Workdir, failureLine(res, err)))
		return
	}
	free, ok := dfFree(string(res.Stdout))
	switch {
	case !ok:
		d.add(CheckHostDisk, h.Name, fmt.Errorf("df of %s answered %q, not a free-space line; check df -Pk %s on the host",
			h.Workdir, firstLine(string(res.Stdout)), h.Workdir))
	case free < HostDiskMinFree:
		d.add(CheckHostDisk, h.Name, fmt.Errorf("%s has %d GiB free, %d GiB are needed; free space there or clean old worktrees",
			h.Workdir, free/kibPerGiB, HostDiskMinFree/kibPerGiB))
	default:
		d.add(CheckHostDisk, h.Name, nil, fmt.Sprintf("%s has %d GiB free", h.Workdir, free/kibPerGiB))
	}
}

// dfFree is the available KiB of the data line of df -Pk output.
func dfFree(out string) (int, bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, false
	}
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < dfMinFields {
		return 0, false
	}
	n, err := strconv.Atoi(f[dfAvailableField])
	return n, err == nil && n >= 0
}
