package scenariocheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/atomicfile"
)

const (
	// BaselineOpenKey is the key of quality/baseline.json that holds the open count (SCENARIOS QL-23).
	BaselineOpenKey = "scenario_open"
	listPerm        = 0o644
	baselineIndent  = "  "
)

// Prune recomputes the open list after a merge (SCENARIOS SC-36): it drops every line whose ID a test in o.Dirs now
// cites and every repeated line, keeps comments, and writes the open count into baseline's scenario_open when
// baseline is set. It returns the dropped IDs.
func Prune(o Options, baseline string) ([]string, error) {
	cited, err := scanTests(o.Dirs)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(o.Open)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s: %w", ErrInput, o.Open, err)
	}
	var kept []string
	var dropped []string
	seen := map[string]bool{}
	count := 0
	for line := range strings.Lines(string(b)) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			kept = append(kept, line)
			continue
		}
		id, _, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
		if cited[id] || seen[line] {
			dropped = append(dropped, id)
			continue
		}
		seen[line] = true
		kept = append(kept, line)
		count++
	}
	if err := atomicfile.Write(o.Open, []byte(strings.Join(kept, "")), listPerm); err != nil {
		return nil, fmt.Errorf("%w: write %s: %w", ErrInput, o.Open, err)
	}
	if baseline == "" {
		return dropped, nil
	}
	return dropped, setOpenCount(baseline, count)
}

// setOpenCount writes n as scenario_open of the baseline file, in the sorted, two-space form ratchet-measure.sh writes.
func setOpenCount(path string, n int) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: cannot read %s: %w", ErrInput, path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var base map[string]any
	if err := dec.Decode(&base); err != nil {
		return fmt.Errorf("%w: %s is no JSON object: %w; restore it from the base branch", ErrInput, path, err)
	}
	base[BaselineOpenKey] = n
	out, err := json.MarshalIndent(base, "", baselineIndent)
	if err != nil {
		return fmt.Errorf("%w: encode %s: %w", ErrInput, path, err)
	}
	if err := atomicfile.Write(path, append(out, '\n'), listPerm); err != nil {
		return fmt.Errorf("%w: write %s: %w", ErrInput, path, err)
	}
	return nil
}
