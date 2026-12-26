package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// ErrCompanion is a scope_companions rule with an invalid glob or one whose allow glob can reach a guarded path.
var ErrCompanion = errors.New("config: invalid scope_companions rule")

// CheckableSection is the line of an owner-path list that starts its checkable part.
const CheckableSection = "[checkable]"

// ScopeCompanion lets fanind add a file matching Allow to a task that owns a file matching When, also while another
// started task holds it (SCENARIOS SC-37).
type ScopeCompanion struct {
	When  string `yaml:"when"`
	Allow string `yaml:"allow"`
}

// validateCompanions refuses a scope_companions glob that is no scope path and an allow glob that can reach a
// workflow, CI guard, verify script or protected path, a quality.guard_paths entry or the project's owner-path list
// (SCENARIOS SC-37).
func validateCompanions(file string, p Project) error {
	if len(p.ScopeCompanions) == 0 {
		return nil
	}
	guards := slices.Concat(pathglob.WorkflowDirs, pathglob.CIGuardPaths, pathglob.ProtectedPaths, pathglob.VerifyScripts)
	if p.Quality != nil {
		guards = append(guards, p.Quality.GuardPaths...)
	}
	owned, err := checkoutOwnerPaths(p)
	if err != nil {
		return fmt.Errorf("%s: scope_companions: %w", file, err)
	}
	guards = append(guards, owned...)
	for i, c := range p.ScopeCompanions {
		for _, g := range []struct{ key, glob string }{{"when", c.When}, {"allow", c.Allow}} {
			key := fmt.Sprintf("scope_companions[%d].%s", i, g.key)
			if err := pathglob.Validate([]string{g.glob}); err != nil {
				return fmt.Errorf("%w: %s: %s: %w", ErrCompanion, file, key, err)
			}
			if strings.ContainsAny(g.glob, "{}") {
				return fmt.Errorf("%w: %s: %s: %q has a brace group; write one rule per alternative", ErrCompanion, file, key, g.glob)
			}
		}
		if n := slices.IndexFunc(guards, func(g string) bool { return pathglob.Intersects(g, c.Allow) }); n >= 0 {
			return fmt.Errorf("%w: %s: scope_companions[%d].allow: %q can reach the guarded path %q, which only the owner "+
				"adds; narrow the glob or drop the rule", ErrCompanion, file, i, c.Allow, guards[n])
		}
	}
	return nil
}

// checkoutOwnerPaths reads the globs of the project's owner-path list, and the list itself, from its checkout. A
// checkout without the file adds only the list: fanind checks each widening against the base branch's list again.
func checkoutOwnerPaths(p Project) (globs []string, err error) {
	name := p.Gate.OwnerPathsFile
	if name == "" {
		return nil, nil
	}
	out := []string{name}
	root, err := os.OpenRoot(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the checkout %s for gate.owner_paths_file: %w; fix path", p.Path, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	body, err := root.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read gate.owner_paths_file %q: %w; fix the file or the key", name, err)
	}
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimSpace(line); line != "" && line != CheckableSection && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out, nil
}
