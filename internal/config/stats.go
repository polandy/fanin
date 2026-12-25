package config

import (
	"fmt"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/internal/model"
)

// ruleStatsTarget is a stats target whose min lies above its max.
const ruleStatsTarget = "stats-target"

// Quantity is a target value: a number, or a duration such as 45m read as seconds.
type Quantity float64

// UnmarshalYAML parses a number or a duration string.
func (q *Quantity) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		*q = Quantity(v)
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: %q is neither a number nor a duration; write 0.6 or 45m", n.Line, s)
	}
	*q = Quantity(d.Seconds())
	return nil
}

// Bound is a target of one measure; an unset side is open.
type Bound struct {
	Min *Quantity `yaml:"min"`
	Max *Quantity `yaml:"max"`
}

func (b Bound) set() bool { return b.Min != nil || b.Max != nil }

// StatsTargets are the targets of fanin.yaml's stats.targets by measure; an unset one keeps its default.
type StatsTargets struct {
	CycleTimeP50          Bound `yaml:"cycle_time_p50"`
	CycleTimeP85          Bound `yaml:"cycle_time_p85"`
	FirstReviewReadyRatio Bound `yaml:"first_review_ready_ratio"`
	ZeroTouchRatio        Bound `yaml:"zero_touch_ratio"`
	TouchFreeRatio        Bound `yaml:"touch_free_ratio"`
	TokensPerMerge        Bound `yaml:"tokens_per_merge"`
	CIRedRatio            Bound `yaml:"ci_red_ratio"`
	SlotUtilisation       Bound `yaml:"slot_utilisation"`
}

// StatsRegression is fanin.yaml's stats.regression; nil keeps the default.
type StatsRegression struct {
	Relative  *float64 `yaml:"relative"`
	MinSample *int     `yaml:"min_sample"`
}

// StatsSonnetCandidate is fanin.yaml's stats.sonnet_candidate; nil keeps the default.
type StatsSonnetCandidate struct {
	MaxDiffLines *int64 `yaml:"max_diff_lines"`
}

// Stats is fanin.yaml's stats section.
type Stats struct {
	SonnetCandidate StatsSonnetCandidate `yaml:"sonnet_candidate"`
	Targets         StatsTargets         `yaml:"targets"`
	Regression      StatsRegression      `yaml:"regression"`
}

func (t StatsTargets) byMeasure() map[model.Measure]Bound {
	return map[model.Measure]Bound{
		model.MeasureCycleP50: t.CycleTimeP50, model.MeasureCycleP85: t.CycleTimeP85,
		model.MeasureFirstReview: t.FirstReviewReadyRatio, model.MeasureZeroTouch: t.ZeroTouchRatio,
		model.MeasureTouchFree:      t.TouchFreeRatio,
		model.MeasureTokensPerMerge: t.TokensPerMerge, model.MeasureCIRed: t.CIRedRatio,
		model.MeasureSlotUtilisation: t.SlotUtilisation,
	}
}

// StatsTargets is the targets the stats API judges against: the defaults with the configured ones laid over them
// (SCENARIOS SF-27).
func (c Config) StatsTargets() model.Targets {
	out := model.DefaultTargets()
	for m, b := range c.Stats.Targets.byMeasure() {
		if b.set() {
			out.Bounds[m] = model.Bound{Min: b.Min.float(), Max: b.Max.float()}
		}
	}
	if v := c.Stats.Regression.Relative; v != nil {
		out.Regression.Relative = *v
	}
	if v := c.Stats.Regression.MinSample; v != nil {
		out.Regression.MinSample = *v
	}
	if v := c.Stats.SonnetCandidate.MaxDiffLines; v != nil {
		out.SonnetMaxDiffLines = *v
	}
	return out
}

func (q *Quantity) float() *float64 {
	if q == nil {
		return nil
	}
	v := float64(*q)
	return &v
}

// checkStats refuses a target whose min lies above its max.
func (t tree) checkStats(c Config) error {
	for m, b := range c.Stats.Targets.byMeasure() {
		if b.Min != nil && b.Max != nil && *b.Min > *b.Max {
			return refErr(t.path(fileFanin), pointer("/stats/targets", string(m)), strconv.FormatFloat(float64(*b.Min), 'g', -1, 64),
				ruleStatsTarget, "above the max of the same target", "lower the min or raise the max")
		}
	}
	return nil
}
