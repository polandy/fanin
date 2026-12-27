package model

// PermissionMode is the claude --permission-mode a worker run starts in (SCENARIOS PM-16).
type PermissionMode string

// The permission modes a worker kind may set.
const (
	// PermissionAuto lets Claude's server-side classifier approve what no rule names; Claude models only.
	PermissionAuto PermissionMode = "auto"
	// PermissionDontAsk denies whatever no allow rule covers, without asking anyone.
	PermissionDontAsk PermissionMode = "dontAsk"
)

// PermissionModes are the modes a worker kind may set; the worker-kinds schema lists the same.
var PermissionModes = []PermissionMode{PermissionAuto, PermissionDontAsk}
