package config

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// VerifyRun is a project's verify_run block with the schema defaults applied.
type VerifyRun struct {
	// Skill is the directory under .claude/skills/ on the base branch the verify agent runs.
	Skill string `yaml:"skill"`
	// RequiredFor are the globs a PR's changed files must match for a verify run to be required.
	RequiredFor []string `yaml:"required_for"`
	// Host is the host the run starts on; always local (SCENARIOS VF-3).
	Host    string   `yaml:"host"`
	Timeout Duration `yaml:"timeout"`
	// Model is the verify agent's model; empty means the worker's.
	Model string `yaml:"model,omitempty"`
	// Maintain says when fanind queues a verify-maintain task of the skill (SCENARIOS VF-29).
	Maintain VerifyMaintain `yaml:"maintain"`
}

// MaintainOff is the verify_run.maintain.schedule that queues no weekly task.
const MaintainOff = "off"

// ruleMaintainSchedule is a verify_run.maintain.schedule whose minute or hour is out of range.
const ruleMaintainSchedule = "maintain-schedule"

// daysPerWeek bounds the weekday field; 7 is Sunday like 0.
const daysPerWeek = 7

// VerifyMaintain is the maintain block of verify_run with the schema defaults applied.
type VerifyMaintain struct {
	// Schedule is the weekly start as `M H * * D`, or MaintainOff; Weekly parses it.
	Schedule string `yaml:"schedule"`
	// OnMappedMerge queues the task after a merge whose changed files match a feature's paths.
	OnMappedMerge bool `yaml:"on_mapped_merge"`
	// Setup is the shell command fanind runs in a maintain run's worktree before its worker starts; empty runs none.
	Setup string `yaml:"setup,omitempty"`
	// SetupTimeout bounds Setup.
	SetupTimeout Duration `yaml:"setup_timeout"`
}

// Weekly is a weekly time: a weekday, hour and minute in local time.
type Weekly struct {
	Day          time.Weekday
	Hour, Minute int
}

var weeklySchedule = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) \* \* ([0-7])$`)

// Weekly parses Schedule; ok is false for MaintainOff.
func (m VerifyMaintain) Weekly() (w Weekly, ok bool, err error) {
	if m.Schedule == MaintainOff {
		return Weekly{}, false, nil
	}
	f := weeklySchedule.FindStringSubmatch(m.Schedule)
	if f == nil {
		return Weekly{}, false, fmt.Errorf("schedule %q is no weekly cron", m.Schedule)
	}
	w.Minute, _ = strconv.Atoi(f[1])
	w.Hour, _ = strconv.Atoi(f[2])
	day, _ := strconv.Atoi(f[3])
	w.Day = time.Weekday(day % daysPerWeek)
	if w.Minute >= minutesPerHour || w.Hour >= hoursPerDay {
		return Weekly{}, false, fmt.Errorf("schedule %q has a minute above 59 or an hour above 23", m.Schedule)
	}
	return w, true, nil
}

// Next is the first time after t, in t's location, that falls on w.
func (w Weekly) Next(t time.Time) time.Time {
	at := time.Date(t.Year(), t.Month(), t.Day(), w.Hour, w.Minute, 0, 0, t.Location())
	at = at.AddDate(0, 0, (int(w.Day)-int(at.Weekday())+daysPerWeek)%daysPerWeek)
	if !at.After(t) {
		at = at.AddDate(0, 0, daysPerWeek)
	}
	return at
}

// On reports whether t, in its location, falls on w.
func (w Weekly) On(t time.Time) bool {
	return t.Weekday() == w.Day && t.Hour() == w.Hour && t.Minute() == w.Minute && t.Second() == 0
}
