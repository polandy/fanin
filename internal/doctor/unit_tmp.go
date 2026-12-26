package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// CheckUnitTmp checks that the fanind unit has no private /tmp, which would hide the runs' temp directories (SP-40).
const CheckUnitTmp = "unit-tmp"

// The systemd properties the check reads, and the values it knows.
const (
	propLoadState  = "LoadState"
	propPrivateTmp = "PrivateTmp"
	unitLoaded     = "loaded"
	tmpShared      = "no"
	tmpPrivate     = "yes"
)

// errPrivateTmp names the fix of a unit that was installed before the runs had temp directories.
var errPrivateTmp = errors.New("unit " + Unit + " has a private /tmp (PrivateTmp=yes): the temp directory fanind makes for a run " +
	"does not exist for the workers in the herdr or hc server; replace PrivateTmp=true by ReadWritePaths=/tmp in the unit, " +
	"run systemctl daemon-reload and restart " + Unit)

// unitTmp fails for a unit with a private /tmp; a unit that cannot be read is a skip, never ok.
func (d *doctor) unitTmp(ctx context.Context) {
	out, err := d.run(ctx, nil, "systemctl", "show", "-p", propLoadState+","+propPrivateTmp, Unit)
	if err != nil {
		d.skip(CheckUnitTmp, Unit, fmt.Sprintf("%s of unit %s not known: %v", propPrivateTmp, Unit, err))
		return
	}
	props := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[k] = v
		}
	}
	switch load, private := props[propLoadState], props[propPrivateTmp]; {
	case load == unitLoaded && private == tmpPrivate:
		d.add(CheckUnitTmp, Unit, errPrivateTmp)
	case load == unitLoaded && private == tmpShared:
		d.add(CheckUnitTmp, Unit, nil, "shares /tmp with the workers")
	default:
		d.skip(CheckUnitTmp, Unit, fmt.Sprintf("%s of unit %s not known: systemctl answered %q", propPrivateTmp, Unit, out))
	}
}
