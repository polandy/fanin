package digest

import (
	"regexp"
	"slices"
	"strings"
)

// MaxErrorLine is the most characters of a Job's FirstError and of each of its Errors.
const MaxErrorLine = 160

// MaxErrors is how many distinct error lines a Job keeps.
const MaxErrors = 10

var (
	errorLine = regexp.MustCompile(`(?i)##\[error\]|\b(?:error|failed|fatal|exception|panic)\b|^--- FAIL|^FAIL\b`)
	anyTime   = regexp.MustCompile(`\d{4}-\d\d-\d\d[T ][\d:.]+Z?`)
	errorTag  = regexp.MustCompile(`^##\[error\]\s*`)
	spaces    = regexp.MustCompile(`\s+`)
	ansi      = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	// keptError matches coverage thresholds, compiler errors (tsc, file:line:col, rustc) and eslint errors.
	keptError = regexp.MustCompile(`^ERROR:\s|(?i:\bcoverage\b.*\b(?:does not meet|not met)\b)|\berror TS\d+:|` +
		`^error(?:\[[A-Z]?\d+\])?:\s|^\S+\.\w+:\d+:\d+:?\s+\S|^\s*\d+:\d+\s+error\s`)
)

// stripANSI is line without its terminal colour and cursor codes.
func stripANSI(line string) string {
	return ansi.ReplaceAllString(line, "")
}

// errorLines keeps msg in the job's Errors when it reads as a kept error and is new, up to MaxErrors.
func (g *group) errorLines(msg string) {
	if len(g.job.Errors) >= MaxErrors || !keptError.MatchString(msg) {
		return
	}
	if n := NormaliseError(msg); n != "" && !slices.Contains(g.job.Errors, n) {
		g.job.Errors = append(g.job.Errors, n)
	}
}

// NormaliseError is line without timestamps, the ##[error] marker and runs of blanks, cut at MaxErrorLine; line and
// column numbers stay.
func NormaliseError(line string) string {
	line = anyTime.ReplaceAllString(strings.TrimSpace(line), "")
	line = errorTag.ReplaceAllString(strings.TrimSpace(line), "")
	line = strings.TrimSpace(spaces.ReplaceAllString(line, " "))
	if r := []rune(line); len(r) > MaxErrorLine {
		line = string(r[:MaxErrorLine])
	}
	return line
}

// nixProgress matches nix fetch and build progress lines, which are normal output and never a failure.
var nixProgress = regexp.MustCompile(`^\s*(?:copying path |building '|these \d+ (?:derivations|paths) will be |` +
	`/nix/store/|(?:fetching|downloading|querying) |\d+(?:\.\d+)? [KMG]iB\b)`)

// terminator matches the line that ends a failing step: make's `***` line or a runner's ##[error] marker.
var terminator = regexp.MustCompile(`^(?:\S+: \*\*\* |##\[error\])`)

// firstError is the normalised first error line of lines, "" for none. Nix progress lines never count; when the
// first hit is the step's terminator, the last line before it names the failure, as in `check-x: ...` then `make: ***`.
func firstError(lines []string) string {
	var prev string
	for _, l := range lines {
		if nixProgress.MatchString(l) {
			continue
		}
		n := NormaliseError(l)
		if errorLine.MatchString(l) && n != "" {
			if terminator.MatchString(strings.TrimSpace(l)) && prev != "" {
				return prev
			}
			return n
		}
		if n != "" {
			prev = n
		}
	}
	return ""
}
