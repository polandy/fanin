package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/pathglob"
)

// ErrLearnPath is a learn.allowed_paths entry that covers a guarded path.
var ErrLearnPath = errors.New("config: learn.allowed_paths covers a guarded path")

// SecretsDir is the directory no learn task may reach.
const SecretsDir = "secrets/"

// Learn turns a recurring red cause of a project into a learn task (SCENARIOS LR-1 to LR-7).
type Learn struct {
	// Enabled switches learning; nil means on exactly when AllowedPaths is set.
	Enabled *bool `yaml:"enabled,omitempty"`
	// Threshold is how many red verdicts of one cause inside the lessons window queue a learn task.
	Threshold int `yaml:"threshold"`
	// Evidence is how many of the newest red verdict texts the task carries.
	Evidence int `yaml:"evidence"`
	// MinTasks is how many tasks must run in the project after a learn merge before its fix is judged.
	MinTasks int `yaml:"min_tasks"`
	// MinDrop is the fall in percent of the cause's reds per task that makes a fix effective.
	MinDrop int `yaml:"min_drop"`
	// CurateAfter is how many learn merges since the last curate task queue the next one (LR-15).
	CurateAfter int `yaml:"curate_after"`
	// InstructionBudget is the most characters of Markdown under AllowedPaths before a curate task; 0 is none (LR-16).
	InstructionBudget int `yaml:"instruction_budget,omitempty"`
	// AllowedPaths are the learn task's allowed_paths.
	AllowedPaths []string `yaml:"allowed_paths,omitempty"`
}

// On reports whether p learns: Enabled when set, else whether AllowedPaths is set.
func (l Learn) On() bool {
	if l.Enabled != nil {
		return *l.Enabled
	}
	return len(l.AllowedPaths) > 0
}

// learnToolGuards are the build, lint, worker-settings and review files a learn task never reaches (LR-24).
var learnToolGuards = []string{"Makefile", ".golangci*", ".claude/settings*.json", ".claude/hooks/",
	".claude/skills/pr-review/", ".claude/overlay/pr-review.md", "shared/claude/"}

// learnGuards are the paths a learn task never reaches: the workflow directories, the CI guard paths, the tool
// guards, secrets and the project's quality.guard_paths.
func learnGuards(q *Quality) []string {
	out := slices.Concat(pathglob.WorkflowDirs, pathglob.CIGuardPaths, learnToolGuards, []string{SecretsDir})
	if q != nil {
		out = append(out, q.GuardPaths...)
	}
	return out
}

// validate refuses an allowed_paths entry that is no scope path or that covers or sits inside a guarded path.
func (l Learn) validate(file string, q *Quality) error {
	if err := pathglob.Validate(l.AllowedPaths); err != nil {
		return fmt.Errorf("%s: learn.allowed_paths: %w", file, err)
	}
	for _, e := range l.AllowedPaths {
		for _, g := range learnGuards(q) {
			if pathglob.Match(e, probe(g)) || pathglob.Match(g, probe(e)) {
				return fmt.Errorf("%w: %s: learn.allowed_paths entry %q reaches %q; a learn task never touches "+
					"workflows, CI guards, build or lint config, worker settings, the review skill, guard_paths or secrets, so name "+
					"narrower paths (a skill is .claude/skills/<skill>/)", ErrLearnPath, file, e, g)
			}
		}
	}
	return nil
}

// probe is one file a path or glob holds: wildcards become a name and a directory gets a file.
func probe(p string) string {
	p = strings.NewReplacer("**", "x", "*", "x", "?", "x").Replace(p)
	if strings.HasSuffix(p, "/") {
		p += "x.yml"
	}
	return p
}
