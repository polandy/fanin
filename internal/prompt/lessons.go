package prompt

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The headings of the lessons section; a red-PR nudge never names done_pr (SCENARIOS GH-60, RC-5).
const (
	LessonsHeading    = "Recent red causes in this project — check before done_pr:"
	LessonsHeadingFix = "Recent red causes in this project — check before you push:"
)

// The caps of the lessons section (SCENARIOS RC-5).
const (
	// MaxLessons is the most lines the section holds.
	MaxLessons = 8
	// MaxLessonLine is the most runes of one line's rule; a longer override is cut.
	MaxLessonLine = 200
	// MaxLessonsBytes is the most bytes of the section after its heading; lines past it are left out.
	MaxLessonsBytes = 1600
)

const (
	lessonsDir = "lessons"
	lessonCut  = "..."
)

var lessonKeyRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Lesson is one checklist line: a red cause key, how often it was red in the window and the rule against it.
type Lesson struct {
	Cause string
	Count int
	Line  string
}

// LessonLine is the shipped one-line rule of the red cause key cause; a key without one (infra, other) is
// ErrTemplate.
func LessonLine(cause string) (string, error) {
	if !lessonKeyRe.MatchString(cause) {
		return "", fmt.Errorf("%w: red cause %q is no cause key; use lowercase letters, digits and dashes", ErrTemplate, cause)
	}
	return readText(templates, templateDir+"/"+lessonsDir+"/"+cause+".md")
}

// lessonsSection renders ls under heading, capped by MaxLessons, MaxLessonLine and MaxLessonsBytes; none is "".
func lessonsSection(heading string, ls []Lesson) string {
	var b strings.Builder
	for i, l := range ls {
		if i >= MaxLessons {
			break
		}
		rule := strings.Join(strings.Fields(l.Line), " ")
		if r := []rune(rule); len(r) > MaxLessonLine {
			rule = string(r[:MaxLessonLine-len(lessonCut)]) + lessonCut
		}
		line := "- " + l.Cause + " (red " + strconv.Itoa(l.Count) + "x): " + rule + "\n"
		if b.Len()+len(line) > MaxLessonsBytes {
			break
		}
		b.WriteString(line)
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n" + heading + "\n" + b.String()
}
