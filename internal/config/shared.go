package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// ErrSharedPath is a scope_shared_paths entry that is no exact file or that reaches a workflow, CI guard or secret.
var ErrSharedPath = errors.New("config: invalid scope_shared_paths entry")

// sharedGlobChars mark an entry as a glob, which scope_shared_paths refuses.
const sharedGlobChars = "*?[{"

// validateShared refuses a default_allowed_paths entry that is no scope path and a scope_shared_paths entry that is no exact file or lies under a workflow directory, a CI
// guard path or secrets/ (SCENARIOS SC-34).
func validateShared(file string, paths, defaultScope []string) error {
	if err := pathglob.Validate(defaultScope); err != nil {
		return fmt.Errorf("%s: default_allowed_paths: %w", file, err)
	}
	if err := pathglob.Validate(paths); err != nil {
		return fmt.Errorf("%s: scope_shared_paths: %w", file, err)
	}
	guards := slices.Concat(pathglob.WorkflowDirs, pathglob.CIGuardPaths, []string{SecretsDir})
	for _, e := range paths {
		if strings.ContainsAny(e, sharedGlobChars) || strings.HasSuffix(e, "/") {
			return fmt.Errorf("%w: %s: %q is a glob or directory; name each shared file exactly", ErrSharedPath, file, e)
		}
		if i := slices.IndexFunc(guards, func(g string) bool { return pathglob.Match(g, e) }); i >= 0 {
			return fmt.Errorf("%w: %s: %q lies under %q; workflows, CI guards and secrets are never shared, "+
				"so drop the entry", ErrSharedPath, file, e, guards[i])
		}
	}
	return nil
}
