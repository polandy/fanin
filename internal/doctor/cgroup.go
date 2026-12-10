package doctor

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// CheckServiceCgroup checks that the hc and herdr servers run outside the cgroup of the fanind unit (HC-24).
const CheckServiceCgroup = "service-cgroup"

// unitCgroup is the cgroup directory name of the fanind unit.
const unitCgroup = Unit + ".service"

// CgroupReader reads the cgroup file of a process.
type CgroupReader interface {
	// Cgroup returns the content of /proc/<pid>/cgroup.
	Cgroup(pid int) (string, error)
}

// procCgroups reads the real /proc.
type procCgroups struct{}

func (procCgroups) Cgroup(pid int) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid))
	return string(b), err
}

// serviceCgroup checks herdr, and hc when a project runs on it.
func (d *doctor) serviceCgroup(ctx context.Context) {
	if d.Cgroups == nil {
		d.Cgroups = procCgroups{}
	}
	d.serverCgroup(ctx, "herdr")
	for _, p := range d.cfg.Projects {
		if p.WorkerRuntime == config.WorkerRuntimeHC {
			d.serverCgroup(ctx, hcProgram)
			return
		}
	}
}

// serverCgroup fails when a process named prog runs in the fanind unit's cgroup; none found is a warning.
func (d *doctor) serverCgroup(ctx context.Context, prog string) {
	out, err := d.run(ctx, nil, "pgrep", "-x", prog)
	fields := strings.Fields(string(out))
	if err != nil || len(fields) == 0 {
		d.warn(CheckServiceCgroup, prog, fmt.Sprintf("%s server not found (pgrep -x %s: %v); start it, then re-run doctor", prog, prog, err))
		return
	}
	for _, f := range fields {
		pid, err := strconv.Atoi(f)
		if err != nil {
			d.add(CheckServiceCgroup, prog, fmt.Errorf("pgrep -x %s answered %q, not a pid: %w", prog, f, err))
			return
		}
		content, err := d.Cgroups.Cgroup(pid)
		if err != nil {
			d.add(CheckServiceCgroup, prog, fmt.Errorf("cgroup of %s pid %d not read (/proc/%d/cgroup): %w", prog, pid, pid, err))
			return
		}
		if inUnitCgroup(content) {
			d.add(CheckServiceCgroup, prog, fmt.Errorf("%s pid %d runs in the cgroup of %s: a stop of the unit kills its workers; "+
				"start %s as its own user service (systemd-run --user or a user unit), never from fanind, then restart it", prog, pid, unitCgroup, prog))
			return
		}
	}
	d.add(CheckServiceCgroup, prog, nil, prog+" pid "+strings.Join(fields, ",")+" outside "+unitCgroup)
}

// inUnitCgroup reports whether any cgroup path of a /proc/<pid>/cgroup file passes through the fanind unit.
func inUnitCgroup(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && strings.Contains("/"+parts[2]+"/", "/"+unitCgroup+"/") {
			return true
		}
	}
	return false
}
