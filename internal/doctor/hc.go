package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// hcProgram is the hc binary; hcMinVersion is the oldest release whose events and error kinds fanin reads.
const (
	hcProgram    = "hc"
	hcMinVersion = "0.1.22"
)

// hc checks hc's version and, for each remote host of the project, that hc knows it; a herdr project gets no row.
func (d *doctor) hc(ctx context.Context, p config.Project) {
	if p.WorkerRuntime != config.WorkerRuntimeHC {
		return
	}
	v, err := d.hcVersion(ctx)
	if err != nil {
		d.add(CheckHC, p.Name, err)
		return
	}
	hosts := p.HostNames()
	for _, host := range hosts {
		subject := p.Name
		if len(hosts) > 1 {
			subject += "/" + host
		}
		if host == config.HostLocal {
			d.add(CheckHC, subject, nil, "hc "+v+" on host "+host)
			continue
		}
		if err := d.hcKnows(ctx, host); err != nil {
			d.add(CheckHC, subject, err)
			continue
		}
		d.add(CheckHC, subject, nil, "hc "+v+" reaches host "+host)
	}
}

// hcVersion is the version of this host's hc, an error when it cannot run workers.
func (d *doctor) hcVersion(ctx context.Context) (string, error) {
	out, err := d.run(ctx, nil, hcProgram, "--version")
	if err != nil {
		return "", fmt.Errorf("hc version not read: %w; install hc %s or newer on this host", err, hcMinVersion)
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(out)), hcProgram+" ")
	have, ok := semver(v)
	if !ok {
		return "", fmt.Errorf("hc --version answered %q, not a version; install hc %s or newer", v, hcMinVersion)
	}
	if want, _ := semver(hcMinVersion); slices.Compare(have, want) < 0 {
		return "", fmt.Errorf("hc %s is older than %s; run hc update", v, hcMinVersion)
	}
	return v, d.onUnitPath(hcProgram)
}

// hcKnows asks hc for its machines and reports a host it does not list.
func (d *doctor) hcKnows(ctx context.Context, host string) error {
	out, err := d.run(ctx, nil, hcProgram, "machine", "ls", "--json")
	if err != nil {
		return fmt.Errorf("hc machines not read for host %s: %w; check hc machine ls", host, err)
	}
	var ls struct {
		Machines []hcMachine `json:"machines"`
	}
	if err := json.Unmarshal(out, &ls); err != nil {
		return fmt.Errorf("hc machine ls answered no machine list for host %s: %w; check hc machine ls --json", host, err)
	}
	if !slices.ContainsFunc(ls.Machines, func(m hcMachine) bool { return m.Name == host }) {
		return fmt.Errorf("hc does not know host %s; run hc machine add %s", host, host)
	}
	return nil
}

// hcMachine is one entry of hc machine ls --json.
type hcMachine struct {
	Name string `json:"name"`
}

// semver parses major.minor.patch.
func semver(v string) ([]int, bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil, false
	}
	n := make([]int, len(parts))
	for i, s := range parts {
		x, err := strconv.Atoi(s)
		if err != nil || x < 0 {
			return nil, false
		}
		n[i] = x
	}
	return n, true
}
