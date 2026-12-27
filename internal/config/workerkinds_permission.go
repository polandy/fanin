package config

import (
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// rulePermissionMode names the permission_mode rule in an error.
const rulePermissionMode = "permission_mode"

// checkPermissionMode checks the permission_mode of kind name; the schema states the same rules (SCENARIOS PM-16).
func checkPermissionMode(path, name string, k WorkerKind) error {
	if k.PermissionMode == "" {
		return nil
	}
	bad := func(what, fix string) error {
		return fmt.Errorf("%w: %s: at %s: %s (rule %s); %s", ErrInvalid, path, pointer("/kinds", name)+"/permission_mode",
			what, rulePermissionMode, fix)
	}
	switch {
	case name == WorkerKindOpencode:
		return bad("not a Claude Code kind", "drop permission_mode; opencode runs in its sandbox")
	case !slices.Contains(model.PermissionModes, k.PermissionMode):
		return bad("an unknown mode", fmt.Sprintf("use one of %v", model.PermissionModes))
	case k.Endpoint != nil && k.PermissionMode == model.PermissionAuto:
		return bad("auto on an endpoint kind", "use "+string(model.PermissionDontAsk)+
			" or drop the key; auto mode needs a Claude model")
	}
	return nil
}
