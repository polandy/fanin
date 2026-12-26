package config

// VerifyStep is one step of a project's verify tier.
type VerifyStep struct {
	Name string `yaml:"name"`
	Run  string `yaml:"run"`
	// Heavy takes the host's verify lease for the step (SCENARIOS AW-19).
	Heavy bool `yaml:"heavy,omitempty"`
}

// ReviewCheck is one review_checks entry of a project file; the schema fills its defaults.
type ReviewCheck struct {
	Kind     string `yaml:"kind"`
	Artifact string `yaml:"artifact"`
	Widths   []int  `yaml:"widths"`
	MaxFiles int    `yaml:"max_files"`
	MaxBytes int64  `yaml:"max_bytes"`
}
