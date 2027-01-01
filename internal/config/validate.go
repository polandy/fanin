package config

import (
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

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
	return validateChain(file, p.Chain)
}
