package learn

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// LabelCurate marks a curate task, next to model.LabelLearn (SCENARIOS LR-15).
const LabelCurate = "curate"

// CurateTitle is the title of a curate task (SCENARIOS LR-15).
const CurateTitle = "learn: curate the learned project instructions"

// instructionExt is the extension of the instruction and skill files the budget counts.
const instructionExt = ".md"

//go:embed curate.md
var curateTemplate string

// Curate fills the curate task template.
type Curate struct {
	Project      string
	AllowedPaths []string
	// Merges are the learn merges since the last curate task, oldest first.
	Merges []model.LearnRow
	// CurateAfter is learn.curate_after; Budget is learn.instruction_budget (0 for none) and Chars what the
	// instructions and skills hold now.
	CurateAfter, Budget, Chars int
	// Lessons is the project's lessons memory.
	Lessons []model.LearnEntry
}

// CurateDue reports whether merges learn merges since the last curate task with curate_after after, and chars
// characters of instructions against budget, queue a curate task; the budget needs at least one new merge
// (SCENARIOS LR-15, LR-16).
func CurateDue(merges, after, chars, budget int) bool {
	if after > 0 && merges >= after {
		return true
	}
	return budget > 0 && chars > budget && merges > 0
}

// CurateText renders the curate task text of c (SCENARIOS LR-18).
func CurateText(c Curate) string {
	lessons := forge.Redact(curateLessons(c.Lessons))
	fence := "```"
	for strings.Contains(lessons, fence) {
		fence += "`"
	}
	return strings.NewReplacer("{{PROJECT}}", c.Project, "{{TRIGGER}}", trigger(c), "{{PATHS}}",
		pathsText(c.AllowedPaths), "{{MERGES}}", mergeLines(c.Merges), "{{FENCE}}", fence,
		"{{LESSONS}}", strings.TrimSuffix(lessons, "\n")).Replace(curateTemplate)
}

func trigger(c Curate) string {
	s := fmt.Sprintf("%d learn task(s) merged since the last curate task (learn.curate_after is %d). ",
		len(c.Merges), c.CurateAfter)
	if c.Budget <= 0 {
		return s + "No learn.instruction_budget is set."
	}
	return s + fmt.Sprintf("The instruction and skill files under the allowed paths hold %d characters; "+
		"learn.instruction_budget is %d.", c.Chars, c.Budget)
}

func mergeLines(rows []model.LearnRow) string {
	if len(rows) == 0 {
		return "- none"
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		verdict := string(r.Verdict)
		if verdict == "" {
			verdict = "not judged yet"
		}
		lines = append(lines, fmt.Sprintf("- task %s%s, %s, cause %s, merge commit %s, verdict %s", r.TaskID,
			prRef(r), r.Kind, r.Cause, commit(r), verdict))
	}
	return strings.Join(lines, "\n")
}

// curateLessons renders every entry with its id, most-hit first.
func curateLessons(list []model.LearnEntry) string {
	if len(list) == 0 {
		return "- none stored\n"
	}
	sorted := slices.Clone(list)
	Order(sorted)
	var b strings.Builder
	for _, e := range sorted {
		b.WriteString("- lesson " + strconv.FormatInt(e.ID, 10) + ": " + strings.TrimPrefix(Entry(e), "- "))
	}
	return b.String()
}

// InstructionChars counts the characters of the Markdown files of fsys under paths: the instructions and skills a
// curate budget weighs. A path that does not exist counts nothing (SCENARIOS LR-16).
func InstructionChars(fsys fs.FS, paths []string) (int, error) {
	seen := map[string]bool{}
	total := 0
	for _, p := range paths {
		err := fs.WalkDir(fsys, root(p), func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || seen[name] || path.Ext(name) != instructionExt || !scope.Match(p, name) {
				return nil
			}
			seen[name] = true
			data, err := fs.ReadFile(fsys, name)
			total += utf8.RuneCount(data)
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, fmt.Errorf("learn: count the instructions under %q: %w", p, err)
		}
	}
	return total, nil
}

// root is the directory before the first wildcard of pattern, the file itself when it has none.
func root(pattern string) string {
	if i := strings.IndexAny(pattern, "*?["); i >= 0 {
		pattern = pattern[:i]
		if j := strings.LastIndex(pattern, "/"); j >= 0 {
			return pattern[:j]
		}
		return "."
	}
	if p := strings.TrimSuffix(pattern, "/"); p != "" {
		return p
	}
	return "."
}

var (
	foldedHeadingRe = regexp.MustCompile(`(?im)^#{2}\s+Folded lessons\s*$`)
	foldedLineRe    = regexp.MustCompile(`(?i)^\s*[-*]\s*(?:lesson\s+)?#?(\d+)\b`)
)

// Folded lists the lesson ids of the "## Folded lessons" section of a curate PR body (SCENARIOS LR-19).
func Folded(body string) []int64 {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	loc := foldedHeadingRe.FindStringIndex(body)
	if loc == nil {
		return nil
	}
	section := body[loc[1]:]
	if next := sectionHeadingRe.FindStringIndex(section); next != nil {
		section = section[:next[0]]
	}
	var out []int64
	for _, l := range strings.Split(section, "\n") {
		if m := foldedLineRe.FindStringSubmatch(l); m != nil {
			if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				out = append(out, id)
			}
		}
	}
	return out
}
