package config

import "fmt"

// AutonomyPolicy says whether fanin decides routine stops itself (SCENARIOS AU-21).
type AutonomyPolicy string

// The autonomy policies.
const (
	PolicyAutopilot AutonomyPolicy = "autopilot"
	PolicyAsk       AutonomyPolicy = "ask"
)

// Keys of the autonomy block and its retired-to-be alias auto_answer.
const (
	keyAutonomy   = "autonomy"
	keyPolicy     = "policy"
	keyAutoAnswer = "auto_answer"
)

// AutonomyLimits bound what fanin does on its own; the schema fills them and each is at least 1.
type AutonomyLimits struct {
	AnswersPerTask int `yaml:"answers_per_task"`
	ResumesPerTask int `yaml:"resumes_per_task"`
	NewTasksPerRun int `yaml:"new_tasks_per_run"`
	MergesPerRun   int `yaml:"merges_per_run"`
}

// Autonomy is a project's autonomy block with the defaults applied.
type Autonomy struct {
	Policy AutonomyPolicy `yaml:"policy"`
	Limits AutonomyLimits `yaml:"limits"`
}

// resolveAutonomy applies the auto_answer alias to p, then derives AutoAnswer from the policy (SCENARIOS AU-22).
// written holds the keys of defaults and the project file, without the schema defaults.
func resolveAutonomy(path string, p *Project, written map[string]any) error {
	if v, ok := written[keyAutoAnswer].(bool); ok {
		block, _ := written[keyAutonomy].(map[string]any)
		_, hasPolicy := block[keyPolicy]
		switch {
		case hasPolicy && v != (p.Autonomy.Policy != PolicyAsk):
			return fmt.Errorf("%w: %s: auto_answer %t contradicts autonomy.policy %s; remove auto_answer",
				ErrInvalid, path, v, p.Autonomy.Policy)
		case !v:
			p.Autonomy.Policy = PolicyAsk
		}
	}
	p.AutoAnswer = p.Autonomy.Policy != PolicyAsk
	return nil
}

// autoAnswerWritten says whether project's file or the defaults set the auto_answer alias.
func (c Config) autoAnswerWritten(project string) bool {
	_, inProject := c.lines[projectFile(project)][pointer("", keyAutoAnswer)]
	_, inDefaults := c.lines[fileFanin][pointer("", keyDefaults, keyAutoAnswer)]
	return inProject || inDefaults
}
