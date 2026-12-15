package model

import (
	"regexp"
	"strings"
)

// minTitleNeedle is the shortest text that names a task by its title; shorter phrases match too much.
const minTitleNeedle = 8

// minTitleWords is the fewest words a title needs to be named by it; a single word is too common.
const minTitleWords = 2

var predecessorPhrase = regexp.MustCompile(`(?i)\b(?:needs|after|requires|depends on|blocked by|predecessor)\s+((?:[^\n.;]|\.[^\s.;])+)`)

// NamedPredecessors returns the open tasks among tasks that text says it needs: a phrase after "needs", "after",
// "requires", "depends on", "blocked by" or "predecessor" that holds a task ID or the task's whole multi-word title.
func NamedPredecessors(text string, tasks []Task) []Task {
	var out []Task
	for _, m := range predecessorPhrase.FindAllStringSubmatch(text, -1) {
		phrase := strings.ToLower(m[1])
		if i := strings.Index(phrase, " on main"); i >= 0 {
			phrase = phrase[:i]
		}
		needle := phrase
		if i, j := strings.Index(phrase, "("), strings.LastIndex(phrase, ")"); i >= 0 && j > i {
			needle = phrase[i+1 : j]
		}
		needle = strings.TrimSpace(needle)
		for _, t := range tasks {
			if t.State.Terminal() || containsTask(out, t.ID) {
				continue
			}
			title := strings.ToLower(strings.TrimSpace(t.Title))
			if mentionsID(phrase, t.ID) || (len(title) >= minTitleNeedle && len(strings.Fields(title)) >= minTitleWords &&
				(strings.Contains(phrase, title) || strings.Contains(needle, title))) {
				out = append(out, t)
			}
		}
	}
	return out
}

func containsTask(ts []Task, id TaskID) bool {
	for _, t := range ts {
		if t.ID == id {
			return true
		}
	}
	return false
}

// mentionsID reports whether lowercase text holds id as a whole word.
func mentionsID(text string, id TaskID) bool {
	return regexp.MustCompile(`(?:^|[^\w-])` + regexp.QuoteMeta(strings.ToLower(string(id))) + `(?:$|[^\w-])`).MatchString(text)
}
