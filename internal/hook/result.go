package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
)

// ExitUnknown is the exit code of a hook that ended without one: it did not start or timed out.
const ExitUnknown = -1

// resultPerm is the mode of a hook result file.
const resultPerm = 0o600

// ErrMalformedResult matches a hook result file that is not a valid Outcome.
var ErrMalformedResult = errors.New("hook: malformed result file")

// Outcome is what a hook that ended leaves in its result file for the next fanind start (SCENARIOS RP-24).
type Outcome struct {
	ExitCode   int       `json:"exit_code"`
	FinishedAt time.Time `json:"finished_at"`
	// LastLine is the failed hook's last output line; empty on exit 0.
	LastLine string `json:"last_line,omitempty"`
}

// ResultName is the name of the result file of the hook after PR pr, inside the merged run's directory.
func ResultName(pr int) string { return "hook-" + strconv.Itoa(pr) + ".json" }

func writeOutcome(path string, o Outcome) error {
	data, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("hook: encode the result file %s: %w", path, err)
	}
	if err := atomicfile.Write(path, data, resultPerm); err != nil {
		return fmt.Errorf("hook: write the result file %s: %w; make its directory writable", path, err)
	}
	return nil
}

// ReadOutcome reads the result file at path; a missing file matches os.ErrNotExist, a broken one
// ErrMalformedResult.
func ReadOutcome(path string) (Outcome, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Outcome{}, fmt.Errorf("hook: read the result file %s: %w", path, err)
	}
	var o Outcome
	if err := json.Unmarshal(data, &o); err != nil {
		return Outcome{}, fmt.Errorf("%w: %s: %w", ErrMalformedResult, path, err)
	}
	if o.FinishedAt.IsZero() || (o.ExitCode != 0 && o.LastLine == "") {
		return Outcome{}, fmt.Errorf("%w: %s has no finished_at, or a failed exit %d without last_line", ErrMalformedResult,
			path, o.ExitCode)
	}
	return o, nil
}
