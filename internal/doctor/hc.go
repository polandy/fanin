package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime/hc"
)

// hcProgram is the hc binary; hcMinVersion is the oldest release whose events and error kinds fanin reads.
const (
	hcProgram    = "hc"
	hcMinVersion = "0.1.22"
)

// hc checks hc's version, protocol generation and, for a remote host, that hc knows it; a herdr project gets no row.
func (d *doctor) hc(ctx context.Context, p config.Project) {
	if p.WorkerRuntime != config.WorkerRuntimeHC {
		return
	}
	out, err := d.run(ctx, nil, hcProgram, "--version")
	if err != nil {
		d.add(CheckHC, p.Name, fmt.Errorf("hc version not read: %w; install hc %s or newer on this host", err, hcMinVersion))
		return
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(out)), hcProgram+" ")
	have, ok := semver(v)
	if !ok {
		d.add(CheckHC, p.Name, fmt.Errorf("hc --version answered %q, not a version; install hc %s or newer", v, hcMinVersion))
		return
	}
	if want, _ := semver(hcMinVersion); slices.Compare(have, want) < 0 {
		d.add(CheckHC, p.Name, fmt.Errorf("hc %s is older than %s; run hc update", v, hcMinVersion))
		return
	}
	if err := d.onUnitPath(hcProgram); err != nil {
		d.add(CheckHC, p.Name, err)
		return
	}
	if err := d.hcGeneration(ctx); err != nil {
		d.add(CheckHC, p.Name, err)
		return
	}
	v = fmt.Sprintf("%s generation %d", v, hc.Generation)
	if p.Host == config.HostLocal {
		d.add(CheckHC, p.Name, nil, "hc "+v+" on host "+p.Host)
		return
	}
	if err := d.hcKnows(ctx, p.Host); err != nil {
		d.add(CheckHC, p.Name, err)
		return
	}
	d.add(CheckHC, p.Name, nil, "hc "+v+" reaches host "+p.Host)
}

// hcGeneration says hello through a one-shot hc connect and checks the protocol generation hc speaks.
func (d *doctor) hcGeneration(ctx context.Context) error {
	hello, err := hc.HelloRequest()
	if err != nil {
		return err
	}
	out, err := d.run(ctx, hello, hcProgram, "connect")
	if err != nil {
		return fmt.Errorf("hc connect did not answer hello: %w; check that hc connect starts on this host", err)
	}
	if _, err := hc.CheckHello(out); err != nil {
		return fmt.Errorf("hc connect: %w", err)
	}
	return nil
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
