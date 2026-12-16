package hygiene

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/clash"
)

// The series keywords a PR body uses and the part of a series pattern each stands for.
var seriesWords = map[string]string{"migration": "migrations", "adr": "adr"}

// maxNumberHints caps the files a body-number violation lists as what the diff has.
const maxNumberHints = 5

var (
	// addedWord marks a body line that says the PR adds something; only such lines are read for numbers.
	addedWord = regexp.MustCompile(`(?i)\b(add|adds|added|adding|new|creates?|created|introduces?|introduced|renumber\w*)\b`)
	// scenarioID is a scenario id such as GH-76, UI-R34 or OA-61.
	scenarioID = regexp.MustCompile(`\b[A-Z]{2,4}-R?\d{1,3}\b`)
	// seriesMention is "migration 0082" or "ADR-0014" in running text.
	seriesMention = regexp.MustCompile(`(?i)\b(migration|adr)[-\s#]*(\d{4})\b`)
	// numberedFile is the base name of a numbered series file such as 0082_task_phase.sql.
	numberedFile = regexp.MustCompile(`^\d{4}[_-][\w.-]+\.\w+$`)
	// scenarioDir is the path part of a scenario file.
	scenarioDir = "scenarios"
)

// BodyNumbers lists the migration files, migration and ADR numbers and scenario ids the PR body names as added that
// the diff does not have (a renumber left them stale). changed is the paths the PR changes, added the text of the
// lines it adds. Only body lines that say something is added are read; none of them is a violation.
func BodyNumbers(body string, series []clash.Series, changed []string, added string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		if !addedWord.MatchString(line) {
			continue
		}
		for _, msg := range lineNumbers(line, series, changed, added) {
			if !seen[msg] {
				seen[msg] = true
				out = append(out, msg)
			}
		}
	}
	return out
}

// lineNumbers lists the stale numbers one body line names.
func lineNumbers(line string, series []clash.Series, changed []string, added string) []string {
	var out []string
	for _, tok := range strings.FieldsFunc(line, tokenSep) {
		if name := path.Base(tok); numberedFile.MatchString(name) && !hasBase(changed, name) {
			out = append(out, fmt.Sprintf("The PR body names the file %s, which the diff does not add or change%s; fix the "+
				"body or the file name.", name, diffHint(series, changed)))
		}
	}
	for _, m := range seriesMention.FindAllStringSubmatch(line, -1) {
		if msg := staleNumber(strings.ToLower(m[1]), m[2], series, changed); msg != "" {
			out = append(out, msg)
		}
	}
	hasScenarios := slices.ContainsFunc(changed, func(f string) bool { return strings.Contains(f, scenarioDir) })
	if hasScenarios && strings.Contains(strings.ToLower(line), "scenario") {
		for _, id := range scenarioID.FindAllString(line, -1) {
			if !strings.Contains(added, id) {
				out = append(out, fmt.Sprintf("The PR body names scenario %s, which the diff does not add to the scenario "+
					"files; fix the body or add the scenario.", id))
			}
		}
	}
	return out
}

// staleNumber says why the series number n a body names with keyword is missing from changed, empty when it is
// there or the diff changes no file of the series.
func staleNumber(keyword, n string, series []clash.Series, changed []string) string {
	var have []string
	for _, s := range series {
		if !strings.Contains(s.Pattern(), seriesWords[keyword]) {
			continue
		}
		for _, f := range changed {
			if num, ok := s.Number(f); ok {
				if num == n {
					return ""
				}
				have = append(have, f)
			}
		}
	}
	if len(have) == 0 {
		return ""
	}
	return fmt.Sprintf("The PR body names %s %s, but the diff has %s; fix the body or renumber the file.", keyword, n,
		strings.Join(have[:min(len(have), maxNumberHints)], ", "))
}

// diffHint lists the numbered series files the diff changes, for the correction text.
func diffHint(series []clash.Series, changed []string) string {
	var have []string
	for _, f := range changed {
		for _, s := range series {
			if _, ok := s.Number(f); ok {
				have = append(have, f)
			}
		}
	}
	if len(have) == 0 {
		return ""
	}
	return " (the diff has " + strings.Join(have[:min(len(have), maxNumberHints)], ", ") + ")"
}

func hasBase(files []string, name string) bool {
	return slices.ContainsFunc(files, func(f string) bool { return path.Base(f) == name })
}

// tokenSep splits a body line into words, dropping the markup around a path.
func tokenSep(r rune) bool { return strings.ContainsRune(" \t`,;:()[]\"'<>*", r) }

// Duplicates lists the series numbers that two files of head share while at least one of them is not on base: a
// branch that merged the base and kept a number the base took meanwhile. head and base are the tracked paths.
func Duplicates(series []clash.Series, head, base []string) []string {
	var out []string
	for _, s := range series {
		byNumber := map[string][]string{}
		var order []string
		for _, f := range head {
			if n, ok := s.Number(f); ok {
				if _, seen := byNumber[n]; !seen {
					order = append(order, n)
				}
				byNumber[n] = append(byNumber[n], f)
			}
		}
		for _, n := range order {
			files := byNumber[n]
			if len(files) < 2 || !slices.ContainsFunc(files, func(f string) bool { return !slices.Contains(base, f) }) {
				continue
			}
			out = append(out, fmt.Sprintf("Number %s of the series %s is used twice: %s. Merge the base branch, renumber "+
				"the file your PR adds to the next free number, and push.", n, s.Pattern(), strings.Join(files, " and ")))
		}
	}
	return out
}

// numberViolations reads the PR's diff and tree in dir and lists the body-number and duplicate-number violations.
func (t Tidy) numberViolations(ctx context.Context, req Request, dir string) ([]string, error) {
	series, err := clash.ParseSeries(req.Project.ClashSeries)
	if err != nil {
		return nil, fmt.Errorf("hygiene: project %s: %w", req.Project.Name, err)
	}
	base, head := remote+"/"+req.Project.Base, remote+"/"+req.Head.HeadBranch
	headFiles, err := t.lines(ctx, dir, "ls-tree", "-r", "--name-only", head)
	if err != nil {
		return nil, err
	}
	baseFiles, err := t.lines(ctx, dir, "ls-tree", "-r", "--name-only", base)
	if err != nil {
		return nil, err
	}
	out := Duplicates(series, headFiles, baseFiles)
	if strings.TrimSpace(req.Head.Body) == "" {
		return out, nil
	}
	changed, err := t.lines(ctx, dir, "diff", "--name-only", "--no-renames", base+"..."+head)
	if err != nil {
		return nil, err
	}
	patch, err := t.git(ctx, dir, "diff", "-U0", "--no-renames", base+"..."+head)
	if err != nil {
		return nil, err
	}
	var added []string
	for _, l := range strings.Split(patch, "\n") {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			added = append(added, l[1:])
		}
	}
	return append(out, BodyNumbers(req.Head.Body, series, changed, strings.Join(added, "\n"))...), nil
}

// lines is the non-empty lines git prints.
func (t Tidy) lines(ctx context.Context, dir string, args ...string) ([]string, error) {
	out, err := t.git(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var res []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			res = append(res, l)
		}
	}
	return res, nil
}
