package config

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ExploreToolBombadil is the only exploration tool adapter.
const ExploreToolBombadil = "bombadil"

// ExploreTimeLimitCeiling is the hard ceiling of explore.max_time_limit.
const ExploreTimeLimitCeiling = 24 * time.Hour

const (
	// ruleExploreSchedule is an explore.schedule that is no daily `M H * * *` cron.
	ruleExploreSchedule = "explore-schedule"
	// ruleExploreTimeLimit is an explore time_limit above max_time_limit, or max_time_limit above the ceiling.
	ruleExploreTimeLimit = "explore-time-limit"
	// ruleExploreSpec is an explore.specs entry that is not a repo-relative path.
	ruleExploreSpec = "explore-spec-relative"
	// keyExplore holds a project's opt-in exploration block, whose defaults come from the schema.
	keyExplore = "explore"
	// minutesPerHour and hoursPerDay bound the daily schedule fields.
	minutesPerHour = 60
	hoursPerDay    = 24
)

// Explore is a project's explore block with the schema defaults applied (SCENARIOS EX-1).
type Explore struct {
	Tool string `yaml:"tool"`
	// Specs are repo-relative spec files; empty means the tool's default properties.
	Specs []string `yaml:"specs"`
	// Schedule is the daily start as `M H * * *`; TimeOfDay parses it.
	Schedule  string   `yaml:"schedule"`
	TimeLimit Duration `yaml:"time_limit"`
	// Launch prints the base URL of a fresh instance; Cleanup removes it.
	Launch        Command  `yaml:"launch"`
	Cleanup       Command  `yaml:"cleanup"`
	LaunchTimeout Duration `yaml:"launch_timeout"`
	// DenyURLs are regexes a launch URL may not match.
	DenyURLs  []string `yaml:"deny_urls"`
	Confirm   bool     `yaml:"confirm"`
	KeepDays  int      `yaml:"keep_days"`
	KeepBytes string   `yaml:"keep_bytes"`
	// MaxTimeLimit caps TimeLimit.
	MaxTimeLimit Duration `yaml:"max_time_limit"`
}

// Command is an argv, written in a project file as a list or as one string split on whitespace.
type Command []string

// UnmarshalYAML reads a string or a list of strings.
func (c *Command) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		*c = strings.Fields(s)
		return nil
	}
	var l []string
	if err := n.Decode(&l); err != nil {
		return fmt.Errorf("line %d: %w; write a command string or a list of arguments", n.Line, err)
	}
	*c = l
	return nil
}

// MarshalYAML writes the argv as a list.
func (c Command) MarshalYAML() (any, error) { return []string(c), nil }

var dailySchedule = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) \* \* \*$`)

// TimeOfDay parses Schedule into the hour and minute of the daily start.
func (e Explore) TimeOfDay() (hour, minute int, err error) {
	m := dailySchedule.FindStringSubmatch(e.Schedule)
	if m == nil {
		return 0, 0, fmt.Errorf("schedule %q is no daily cron", e.Schedule)
	}
	minute, _ = strconv.Atoi(m[1])
	hour, _ = strconv.Atoi(m[2])
	if minute >= minutesPerHour || hour >= hoursPerDay {
		return 0, 0, fmt.Errorf("schedule %q has a minute above 59 or an hour above 23", e.Schedule)
	}
	return hour, minute, nil
}

// checkExplore refuses an explore block the schema cannot judge: schedule, time bounds, spec paths and regexes.
func checkExplore(cfgPath string, p Project) error {
	e := p.Explore
	if e == nil {
		return nil
	}
	base := "/" + keyExplore
	if _, _, err := e.TimeOfDay(); err != nil {
		return refErr(cfgPath, base+"/schedule", e.Schedule, ruleExploreSchedule, "no valid daily time ("+err.Error()+")",
			`write "M H * * *", such as "0 2 * * *"`)
	}
	if e.MaxTimeLimit.Std() > ExploreTimeLimitCeiling {
		return refErr(cfgPath, base+"/max_time_limit", e.MaxTimeLimit.Std().String(), ruleExploreTimeLimit,
			"above the ceiling "+ExploreTimeLimitCeiling.String(), "use at most "+ExploreTimeLimitCeiling.String())
	}
	if e.TimeLimit > e.MaxTimeLimit {
		return refErr(cfgPath, base+"/time_limit", e.TimeLimit.Std().String(), ruleExploreTimeLimit,
			"above max_time_limit "+e.MaxTimeLimit.Std().String(), "lower it or raise max_time_limit")
	}
	for i, s := range e.Specs {
		if path.IsAbs(s) || path.Clean(s) == ".." || strings.HasPrefix(path.Clean(s), "../") {
			return refErr(cfgPath, pointer(base+"/specs", fmt.Sprint(i)), s, ruleExploreSpec, "not a repo-relative path",
				"give a path inside the checkout such as explore/login.ts")
		}
	}
	for i, r := range e.DenyURLs {
		if _, err := regexp.Compile(r); err != nil {
			return refErr(cfgPath, pointer(base+"/deny_urls", fmt.Sprint(i)), r, ruleRegexp, "no valid regexp ("+err.Error()+")",
				"fix the pattern")
		}
	}
	return nil
}
