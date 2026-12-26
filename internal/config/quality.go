package config

// Quality is a project's quality block with the schema defaults applied. fanin runs no check itself: it knows the
// mirror command, reads the report and guards the files.
type Quality struct {
	// Preset lists the check presets (go, web-ts, php, nix, shell) the project's setup is built from.
	Preset []string `yaml:"preset,omitempty"`
	// Mirror is the one CI mirror command the push hook and the gate run; empty keeps the project's verify steps.
	Mirror string `yaml:"mirror,omitempty"`
	// Report is the CI artifact name that holds quality-report.json.
	Report string `yaml:"report,omitempty"`
	// APIPaths are the globs of the project's API surface.
	APIPaths []string `yaml:"api_paths,omitempty"`
	// GuardPaths are the globs of files whose loosening needs the owner's go.
	GuardPaths []string `yaml:"guard_paths,omitempty"`
	// PromoteAfter is how often a finding recurs before it moves one rung down the ladder.
	PromoteAfter int `yaml:"promote_after"`
	// Nightly lists the nightly checks (mutation, bombadil, formal) the project's CI runs.
	Nightly []string `yaml:"nightly,omitempty"`
	// AutoTaskLimit is the most tasks fanin opens by itself from quality findings at once.
	AutoTaskLimit int `yaml:"auto_task_limit"`
	// LessonDecayWeeks is how many weeks without a hit move a lesson to the cold archive (SCENARIOS QL-26).
	LessonDecayWeeks int `yaml:"lesson_decay_weeks"`
	// LessonBudgetBytes caps the lessons block of a worker prompt (SCENARIOS QL-27).
	LessonBudgetBytes int `yaml:"lesson_budget_bytes"`
}
