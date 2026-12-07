package digest

import (
	"regexp"
	"strings"
)

// MaxErrorLine is the most characters of a Job's FirstError.
const MaxErrorLine = 160

var (
	errorLine = regexp.MustCompile(`(?i)##\[error\]|\b(?:error|failed|fatal|exception|panic)\b|^--- FAIL|^FAIL\b`)
	anyTime   = regexp.MustCompile(`\d{4}-\d\d-\d\d[T ][\d:.]+Z?`)
	errorTag  = regexp.MustCompile(`^##\[error\]\s*`)
	spaces    = regexp.MustCompile(`\s+`)
)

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

// firstError is the normalised first line of lines that reads as an error, or "".
func firstError(lines []string) string {
	for _, l := range lines {
		if errorLine.MatchString(l) {
			if n := NormaliseError(l); n != "" {
				return n
			}
		}
	}
	return ""
}
