// Package clash finds files two open PRs of one project add that cannot both merge: the same path, or the same
// number in a numbered series such as the ADRs (SCENARIOS CH-30..CH-37).
package clash

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/model"
)

// DefaultSeries is the series of a project without clash_series: ADR files numbered `adr/NNNN-` and store
// migrations numbered `migrations/NNNN_` (SCENARIOS MG-30).
var DefaultSeries = []string{`adr/(\d{4})-`, `migrations/(\d{4})_`}

// ErrSeries is a clash_series entry that is no regexp with exactly one capture group.
var ErrSeries = errors.New("clash: invalid series pattern")

// Series is one numbered series: a regexp whose one capture group is the number.
type Series struct {
	pattern string
	re      *regexp.Regexp
}

// ParseSeries compiles the patterns; none means DefaultSeries.
func ParseSeries(patterns []string) ([]Series, error) {
	if len(patterns) == 0 {
		patterns = DefaultSeries
	}
	out := make([]Series, 0, len(patterns))
	for i, pat := range patterns {
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("%w: clash_series[%d] %q does not compile: %w; fix the regexp", ErrSeries, i, pat, err)
		}
		if re.NumSubexp() != 1 {
			return nil, fmt.Errorf("%w: clash_series[%d] %q has %d capture groups; give it exactly one for the number",
				ErrSeries, i, pat, re.NumSubexp())
		}
		out = append(out, Series{pattern: pat, re: re})
	}
	return out, nil
}

// number returns the number path carries in the series.
func (s Series) number(path string) (string, bool) {
	m := s.re.FindStringSubmatch(path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// Entry is one open PR with the paths it adds.
type Entry struct {
	Task  model.TaskID
	PR    int
	Added []string
}

// Slot is what two PRs both take: Path, or Number of the series with pattern Series.
type Slot struct {
	Path   string
	Series string
	Number string
}

// String names the slot for a note and a status.
func (s Slot) String() string {
	if s.Path != "" {
		return "path " + s.Path
	}
	return fmt.Sprintf("number %s of series %s", s.Number, s.Series)
}

// Clash is a slot two PRs take; Keep opened first and keeps it, Yield opened later and must move.
type Clash struct {
	Keep, Yield Entry
	Slot        Slot
	// KeepPath and YieldPath are the files that take the slot.
	KeepPath, YieldPath string
}

// Key identifies the clash per pair of PRs and slot, for dedupe.
func (c Clash) Key() string {
	slot := c.Slot.Path
	if slot == "" {
		slot = c.Slot.Series + "#" + c.Slot.Number
	}
	return fmt.Sprintf("%d/%d/%s", c.Keep.PR, c.Yield.PR, slot)
}

// Detect returns every clash among entries, ordered by pair, then paths before numbers.
func Detect(series []Series, entries []Entry) []Clash {
	sorted := slices.SortedFunc(slices.Values(entries), func(a, b Entry) int { return a.PR - b.PR })
	var out []Clash
	for i, keep := range sorted {
		for _, yield := range sorted[i+1:] {
			out = append(out, pair(series, keep, yield)...)
		}
	}
	return out
}

// pair returns the clashes of the earlier PR keep with the later PR yield.
func pair(series []Series, keep, yield Entry) []Clash {
	var out []Clash
	for _, path := range keep.Added {
		if slices.Contains(yield.Added, path) {
			out = append(out, Clash{Keep: keep, Yield: yield, Slot: Slot{Path: path}, KeepPath: path, YieldPath: path})
		}
	}
	for _, s := range series {
		for _, kp := range keep.Added {
			n, ok := s.number(kp)
			if !ok {
				continue
			}
			for _, yp := range yield.Added {
				if yn, ok := s.number(yp); ok && yn == n {
					out = append(out, Clash{Keep: keep, Yield: yield, KeepPath: kp, YieldPath: yp,
						Slot: Slot{Series: s.pattern, Number: n}})
				}
			}
		}
	}
	return out
}

// NextFree returns the number above every one the series of slot has in files, as wide as the slot's number; ""
// for a path slot or a series that is not configured.
func NextFree(series []Series, slot Slot, files []string) string {
	if slot.Series == "" {
		return ""
	}
	for _, s := range series {
		if s.pattern != slot.Series {
			continue
		}
		highest := 0
		for _, f := range files {
			if n, ok := s.number(f); ok {
				if v, err := strconv.Atoi(n); err == nil {
					highest = max(highest, v)
				}
			}
		}
		if v, err := strconv.Atoi(slot.Number); err == nil {
			highest = max(highest, v)
		}
		return fmt.Sprintf("%0*d", len(slot.Number), highest+1)
	}
	return ""
}
