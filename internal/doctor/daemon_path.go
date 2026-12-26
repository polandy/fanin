package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CheckDaemonPath checks that fanind's tools resolve on the PATH of the fanind unit, not the shell's (HC-18).
const CheckDaemonPath = "daemon-path"

// daemonTools are the programs fanind runs itself; each must resolve on the PATH of its unit.
var daemonTools = []string{"hc", "gh", "git", "claude"}

const envPrefix = "PATH="

// errUnitNoPath is the unit's Environment without a PATH entry.
var errUnitNoPath = errors.New("the unit sets no PATH")

// daemonPath reads the PATH of the fanind unit and resolves every daemon tool with it. A unit that cannot be
// read or sets no PATH is a skip, never a verdict from the shell's PATH.
func (d *doctor) daemonPath(ctx context.Context) {
	d.unitPath, d.unitPathErr = d.readUnitPath(ctx)
	for _, tool := range daemonTools {
		if !d.unitPathKnown() {
			d.skip(CheckDaemonPath, tool, fmt.Sprintf("PATH of unit %s not known: %v", Unit, d.unitPathErr))
			continue
		}
		err := d.onUnitPath(tool)
		d.add(CheckDaemonPath, tool, err, "on the PATH of unit "+Unit)
	}
}

// unitPathKnown reports whether the unit's PATH was read.
func (d *doctor) unitPathKnown() bool { return d.unitPathErr == nil }

// readUnitPath returns the PATH from the unit's Environment.
func (d *doctor) readUnitPath(ctx context.Context) (string, error) {
	out, err := d.run(ctx, nil, "systemctl", "show", Unit, "-p", "Environment", "--value")
	if err != nil {
		return "", err
	}
	for _, f := range strings.Fields(strings.TrimPrefix(strings.TrimSpace(string(out)), "Environment=")) {
		if v, ok := strings.CutPrefix(strings.Trim(f, `"`), envPrefix); ok {
			return v, nil
		}
	}
	return "", errUnitNoPath
}

// onUnitPath is nil when tool resolves on the unit's PATH or that PATH is unknown, else an error that names
// the directory of the shell's tool to add.
func (d *doctor) onUnitPath(tool string) error {
	if !d.unitPathKnown() {
		return nil
	}
	find := d.FindInPath
	if find == nil {
		find = findExecutable
	}
	if _, err := find(tool, d.unitPath); err == nil {
		return nil
	}
	hint := "add its directory to the path of unit " + Unit
	if shell, err := find(tool, d.Getenv("PATH")); err == nil {
		hint = fmt.Sprintf("add %s to the path of unit %s", filepath.Dir(shell), Unit)
	}
	return fmt.Errorf("%s is not on the PATH of unit %s (PATH=%s); %s", tool, Unit, d.unitPath, hint)
}

// findExecutable resolves name in the dirs of path the way a shell does.
func findExecutable(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		full := filepath.Join(dir, name)
		if fi, err := os.Stat(full); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}
