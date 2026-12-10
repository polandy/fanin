package metrics_test

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	sampleLine = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{([a-zA-Z_][a-zA-Z0-9_]*="(?:[^"\\]|\\.)*"(?:,[a-zA-Z_][a-zA-Z0-9_]*="(?:[^"\\]|\\.)*")*)?\})? (\S+)$`)
	metaLine   = regexp.MustCompile(`^# (HELP|TYPE) ([a-zA-Z_:][a-zA-Z0-9_:]*) (.+)$`)
	leLabel    = regexp.MustCompile(`(?:^|,)le="([^"]*)"`)
)

// parseProm checks body against the Prometheus text format 0.0.4: every sample belongs to a family declared by
// TYPE before it, no series repeats, and each histogram series has rising buckets ending in +Inf equal to its count.
func parseProm(body string) error {
	types := map[string]string{}
	seen := map[string]bool{}
	type hist struct {
		last, inf, count float64
		hasInf, hasCount bool
		hasSum           bool
	}
	hists := map[string]*hist{}
	for i, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			m := metaLine.FindStringSubmatch(line)
			if m == nil {
				return fmt.Errorf("line %d: bad comment %q", i+1, line)
			}
			if m[1] == "TYPE" {
				if _, dup := types[m[2]]; dup {
					return fmt.Errorf("line %d: second TYPE of %s", i+1, m[2])
				}
				switch m[3] {
				case "counter", "gauge", "histogram", "summary", "untyped":
				default:
					return fmt.Errorf("line %d: unknown type %q", i+1, m[3])
				}
				types[m[2]] = m[3]
			}
			continue
		}
		m := sampleLine.FindStringSubmatch(line)
		if m == nil {
			return fmt.Errorf("line %d: bad sample %q", i+1, line)
		}
		name, labels, value := m[1], m[3], m[4]
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("line %d: value %q: %w", i+1, value, err)
		}
		if seen[name+"{"+labels+"}"] {
			return fmt.Errorf("line %d: series %s{%s} repeats", i+1, name, labels)
		}
		seen[name+"{"+labels+"}"] = true
		family, suffix := name, ""
		for _, s := range []string{"_bucket", "_sum", "_count"} {
			if base, ok := strings.CutSuffix(name, s); ok && types[base] == "histogram" {
				family, suffix = base, s
			}
		}
		if _, ok := types[family]; !ok {
			return fmt.Errorf("line %d: %s has no TYPE before it", i+1, name)
		}
		if suffix == "" {
			continue
		}
		key := family + "{" + leLabel.ReplaceAllString(labels, "") + "}"
		h := hists[key]
		if h == nil {
			h = &hist{}
			hists[key] = h
		}
		switch suffix {
		case "_bucket":
			le := leLabel.FindStringSubmatch(labels)
			if le == nil {
				return fmt.Errorf("line %d: bucket without le", i+1)
			}
			if v < h.last {
				return fmt.Errorf("line %d: bucket %s falls below the one before", i+1, le[1])
			}
			h.last = v
			if le[1] == "+Inf" {
				h.inf, h.hasInf = v, true
			}
		case "_count":
			h.count, h.hasCount = v, true
		case "_sum":
			h.hasSum = true
		}
	}
	for key, h := range hists {
		if !h.hasInf || !h.hasCount || !h.hasSum || h.inf != h.count {
			return fmt.Errorf("histogram %s: +Inf %v (set %v), count %v (set %v), sum set %v", key, h.inf, h.hasInf,
				h.count, h.hasCount, h.hasSum)
		}
	}
	return nil
}
