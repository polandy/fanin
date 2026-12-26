package config

// Operator is fanin.yaml's operator section: what fanind may do about the owner's own recurring work (LR-21).
type Operator struct {
	// FixProject is the project of fanind's own repository, where the diagnosis task is queued; empty turns it off.
	FixProject string `yaml:"fix_project"`
}
