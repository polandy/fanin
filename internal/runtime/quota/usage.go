package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The usage windows a reading must carry (SCENARIOS QD-2).
const (
	WindowFiveHour = "five_hour"
	WindowWeekly   = "weekly"
)

// The knobs of quota-aware dispatch (SCENARIOS QD-3 to QD-8).
const (
	// MinNeedRuns is how many finished runs the ledger needs before its median replaces need_tokens.
	MinNeedRuns = 3
	// ReadEvery is how long one reading of a kind serves dispatch before it is read again.
	ReadEvery = time.Minute
	// ReadTimeout bounds one run of a usage command.
	ReadTimeout = 30 * time.Second
	// fullPct is a window used up.
	fullPct = 100
)

// ErrUsageUnknown is a usage reading that cannot be trusted: dispatch treats it as no runway, never as plenty.
var ErrUsageUnknown = errors.New("quota: usage unknown")

// Window is one usage window of a reading; Model, when set, scopes it to models whose name contains it.
type Window struct {
	Name     string    `json:"name"`
	UsedPct  float64   `json:"used_pct"`
	ResetsAt time.Time `json:"resets_at"`
	Model    string    `json:"model,omitempty"`
}

// Reading is the usage of one worker kind's account.
type Reading struct {
	Windows []Window `json:"windows"`
}

// ParseReading reads a usage command's output: a JSON Reading with a five_hour and a weekly window. Anything else
// is ErrUsageUnknown (SCENARIOS QD-2).
func ParseReading(out []byte) (Reading, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	var r Reading
	if err := dec.Decode(&r); err != nil {
		return Reading{}, fmt.Errorf("%w: output is not the JSON reading {\"windows\": [...]}: %w", ErrUsageUnknown, err)
	}
	seen := map[string]bool{}
	for i, w := range r.Windows {
		switch {
		case w.Name != WindowFiveHour && w.Name != WindowWeekly:
			return Reading{}, fmt.Errorf("%w: window %d has name %q; use %s or %s", ErrUsageUnknown, i, w.Name,
				WindowFiveHour, WindowWeekly)
		case w.UsedPct < 0 || w.UsedPct > fullPct:
			return Reading{}, fmt.Errorf("%w: window %s has used_pct %v; it must lie between 0 and 100",
				ErrUsageUnknown, w.Name, w.UsedPct)
		case w.ResetsAt.IsZero():
			return Reading{}, fmt.Errorf("%w: window %s has no resets_at; give an RFC 3339 time", ErrUsageUnknown,
				w.Name)
		}
		if w.Model == "" {
			seen[w.Name] = true
		}
	}
	for _, name := range []string{WindowFiveHour, WindowWeekly} {
		if !seen[name] {
			return Reading{}, fmt.Errorf("%w: the reading has no %s window for all models", ErrUsageUnknown, name)
		}
	}
	return r, nil
}

// Capacity is the billable tokens a full window holds, per window.
type Capacity struct {
	FiveHour, Weekly int64
}

func (c Capacity) of(window string) int64 {
	if window == WindowFiveHour {
		return c.FiveHour
	}
	return c.Weekly
}

// Shortfall is a window whose runway does not cover a run's need, and when it resets.
type Shortfall struct {
	Window       string
	Runway, Need int64
	Until        time.Time
}

// Describe is the event text of a planned wait on s.
func (s Shortfall) Describe(kind string) string {
	return fmt.Sprintf("%s %s runway %d tokens below need %d, waits until %s", kind, s.Window, s.Runway, s.Need,
		s.Until.UTC().Format(ClockFormat))
}

// DescribeUnknown is the event text of a planned wait on an unknown reading, read again at next.
func DescribeUnknown(kind string, next time.Time) string {
	return fmt.Sprintf("%s usage unknown, read again at %s", kind, next.UTC().Format(ClockFormat))
}

// DescribeWarning is the event and note text of a window past the warning share.
func DescribeWarning(kind string, w Window) string {
	name := w.Name
	if w.Model != "" {
		name += " (" + w.Model + ")"
	}
	return fmt.Sprintf("%s %s at %.0f%% of its window, resets %s", kind, name, w.UsedPct,
		w.ResetsAt.UTC().Format(ClockFormat))
}

func (w Window) applies(model string) bool {
	return w.Model == "" || strings.Contains(strings.ToLower(model), strings.ToLower(w.Model))
}

// Short returns the window whose runway does not cover need for model; of several, the one that resets last, since
// the run waits for all of them (SCENARIOS QD-3).
func (r Reading) Short(model string, need int64, c Capacity) (Shortfall, bool) {
	var out Shortfall
	found := false
	for _, w := range r.Windows {
		if !w.applies(model) {
			continue
		}
		runway := int64(float64(c.of(w.Name)) * (fullPct - w.UsedPct) / fullPct)
		if runway >= need {
			continue
		}
		if !found || w.ResetsAt.After(out.Until) {
			out, found = Shortfall{Window: w.Name, Runway: runway, Need: need, Until: w.ResetsAt}, true
		}
	}
	return out, found
}

// Over lists the windows at or past pct percent use, in reading order (SCENARIOS QD-8).
func (r Reading) Over(pct int) []Window {
	return slices.DeleteFunc(slices.Clone(r.Windows), func(w Window) bool { return w.UsedPct < float64(pct) })
}
