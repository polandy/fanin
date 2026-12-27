package config

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ErrGuardCheck is a gate.guard_check block where none is allowed or with a mode that has nothing to check.
var ErrGuardCheck = errors.New("config: invalid gate.guard_check")

// GuardMode says whether the guard check of a project runs and whether its answer counts.
type GuardMode string

// The modes of gate.guard_check.mode.
const (
	GuardModeOff    GuardMode = "off"
	GuardModeShadow GuardMode = "shadow"
	GuardModeOn     GuardMode = "on"
)

// The values of a missing key live here and not in the schema, so a schema change cannot turn the check on.
const (
	defaultGuardModel   = "opus"
	defaultGuardTimeout = Duration(15 * time.Minute)
)

const (
	keyGate       = "gate"
	keyGuardCheck = "guard_check"
)

// GuardCheck is a project's gate.guard_check block.
type GuardCheck struct {
	Mode    GuardMode `yaml:"mode,omitempty"`
	Model   string    `yaml:"model,omitempty"`
	Timeout Duration  `yaml:"timeout,omitempty"`
}

// Effective returns g with each missing key filled.
func (g GuardCheck) Effective() GuardCheck {
	return GuardCheck{
		Mode:    cmp.Or(g.Mode, GuardModeOff),
		Model:   cmp.Or(g.Model, defaultGuardModel),
		Timeout: cmp.Or(g.Timeout, defaultGuardTimeout),
	}
}

// MarshalYAML prints a set block with its missing keys filled, as config effective shows it.
func (g GuardCheck) MarshalYAML() (any, error) {
	type printed GuardCheck
	return printed(g.Effective()), nil
}

// refuseGuardDefaults refuses the block under the daemon file's defaults: the mode is a decision per project.
func refuseGuardDefaults(daemon doc) error {
	defaults, _ := daemon.m[keyDefaults].(map[string]any)
	gate, _ := defaults[keyGate].(map[string]any)
	if _, ok := gate[keyGuardCheck]; !ok {
		return nil
	}
	return fmt.Errorf("%w: %s: at %s: set it in each project file, not under %s", ErrGuardCheck, daemon.path,
		pointer("", keyDefaults, keyGate, keyGuardCheck), keyDefaults)
}

// validateGuardCheck refuses a mode other than off for a project that lists no guarded file.
func validateGuardCheck(file string, p Project) error {
	mode := p.Gate.GuardCheck.Effective().Mode
	if mode == GuardModeOff || p.Gate.OwnerPathsFile != "" || (p.Quality != nil && len(p.Quality.GuardPaths) > 0) {
		return nil
	}
	return fmt.Errorf("%w: %s: gate.guard_check.mode %q has nothing to check; set gate.owner_paths_file or "+
		"quality.guard_paths, or set the mode to %q", ErrGuardCheck, file, mode, GuardModeOff)
}

// ErrReservedProjectName refuses a project file whose name is the global scope of the owner settings.
var ErrReservedProjectName = errors.New("reserved project name")

// validateProject runs the checks of a merged project that the schema cannot express.
func validateProject(file string, p Project) error {
	if projectName(file) == model.OwnerScopeGlobal {
		return fmt.Errorf("%w: %s: project %q is the scope of the global owner settings; rename the file",
			ErrReservedProjectName, file, model.OwnerScopeGlobal)
	}
	if err := p.Learn.validate(file, p.Quality); err != nil {
		return err
	}
	if err := validateShared(file, p.ScopeSharedPaths, p.DefaultAllowedPaths); err != nil {
		return err
	}
	if err := validateCompanions(file, p); err != nil {
		return err
	}
	if err := validateChain(file, p.Chain); err != nil {
		return err
	}
	return validateGuardCheck(file, p)
}
