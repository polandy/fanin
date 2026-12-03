// Package scenariocheck reads the scenario IDs of the acceptance list and checks that each one is cited by a test
// or accepted through an exception or an open mark.
package scenariocheck

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	// ErrInput means a file or directory the check needs cannot be read, or holds no scenarios.
	ErrInput = errors.New("scenariocheck: unusable input")
	// ErrBadMark means an exception or open mark names an unknown or tested ID, has no reason, or is listed twice.
	ErrBadMark = errors.New("scenariocheck: bad mark")
)

const (
	idPattern          = `[A-Z]+-[0-9]+`
	skipVendor         = "vendor"
	skipTestdata       = "testdata"
	skipGit            = ".git"
	testFileSuffix     = "_test.go"
	scenarioFileSuffix = ".md"
)

var (
	idRe      = regexp.MustCompile(idPattern)
	definedRe = regexp.MustCompile(`^\*\*(` + idPattern + `)\*\*(?:[ :].*)?$`)
	sectionRe = regexp.MustCompile(`^## [0-9]+\. `)
	citedRe   = regexp.MustCompile(`(?:Test[A-Za-z0-9_]*/|t\.Run\("|see SCENARIOS )` + idPattern + `(?:[, /]+` + idPattern + `)*`)
)

// Options names the inputs of a check. Exceptions and Open are optional list files of "ID<TAB>reason" lines.
type Options struct {
	Scenarios  string   // the acceptance list: one file or a directory of area files
	Dirs       []string // Go source directories scanned for test citations
	Exceptions string   // retired or out-of-repo behaviour; counts as covered
	Open       string   // behaviour without a test yet; accepted and listed
}

// Section is one numbered heading of the acceptance list.
type Section struct {
	Title   string
	Total   int
	Missing []string
}

// Result is the outcome of a check.
type Result struct {
	Sections []Section
	Unknown  []string // IDs that tests cite and the list does not define
	Open     []string // IDs accepted through an open mark
}

// Report returns one line per section.
func (r Result) Report() []string {
	lines := make([]string, 0, len(r.Sections))
	for _, s := range r.Sections {
		line := fmt.Sprintf("%s: %d of %d covered", s.Title, s.Total-len(s.Missing), s.Total)
		if len(s.Missing) > 0 {
			line += ", missing: " + strings.Join(s.Missing, " ")
		}
		lines = append(lines, line)
	}
	return lines
}

// MissingSections counts the sections with a scenario that has no test and no mark.
func (r Result) MissingSections() int {
	n := 0
	for _, s := range r.Sections {
		if len(s.Missing) > 0 {
			n++
		}
	}
	return n
}

// Check scans the inputs and returns the coverage. Marks that name an undefined or tested ID, lack a reason or
// repeat an ID return ErrBadMark; unreadable inputs return ErrInput.
func Check(o Options) (Result, error) {
	sections, ids, err := parseScenarios(o.Scenarios)
	if err != nil {
		return Result{}, err
	}
	cited, err := scanTests(o.Dirs)
	if err != nil {
		return Result{}, err
	}
	exceptions, err := readMarks(o.Exceptions, ids, cited)
	if err != nil {
		return Result{}, err
	}
	open, err := readMarks(o.Open, ids, cited)
	if err != nil {
		return Result{}, err
	}
	for id := range open {
		if exceptions[id] {
			return Result{}, fmt.Errorf("%w: %s is both an exception and open; keep one line: %s", ErrBadMark, id, o.Open)
		}
	}
	var res Result
	for id := range cited {
		if !ids[id] {
			res.Unknown = append(res.Unknown, id)
		}
	}
	sort.Strings(res.Unknown)
	for id := range open {
		res.Open = append(res.Open, id)
	}
	sort.Strings(res.Open)
	for _, s := range sections {
		sec := Section{Title: s.title, Total: len(s.ids)}
		for _, id := range s.ids {
			if !cited[id] && !exceptions[id] && !open[id] {
				sec.Missing = append(sec.Missing, id)
			}
		}
		res.Sections = append(res.Sections, sec)
	}
	return res, nil
}

type rawSection struct {
	title string
	ids   []string
}

// parseScenarios reads path, a scenarios file or a directory of *.md area files read in name order. An ID defined
// in two files is an error.
func parseScenarios(path string) ([]rawSection, map[string]bool, error) {
	files, err := scenarioFiles(path)
	if err != nil {
		return nil, nil, err
	}
	var sections []rawSection
	ids := map[string]bool{}
	owner := map[string]string{}
	for _, file := range files {
		secs, fileIDs, err := parseScenarioFile(file)
		if err != nil {
			return nil, nil, err
		}
		for id := range fileIDs {
			if prev, ok := owner[id]; ok {
				return nil, nil, fmt.Errorf("%w: %s is defined in %s and %s; keep one definition", ErrInput, id, prev, file)
			}
			owner[id] = file
			ids[id] = true
		}
		sections = append(sections, secs...)
	}
	if len(ids) == 0 {
		return nil, nil, fmt.Errorf("%w: no scenario IDs (**XX-n**) found in %s", ErrInput, path)
	}
	return sections, ids, nil
}

func scenarioFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s: %w; pass the scenarios file or directory with -scenarios", ErrInput, path, err)
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s: %w; pass the scenarios file or directory with -scenarios", ErrInput, path, err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), scenarioFileSuffix) {
			files = append(files, filepath.Join(path, e.Name()))
		}
	}
	return files, nil
}

func parseScenarioFile(path string) ([]rawSection, map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: cannot read %s: %w; pass the scenarios file or directory with -scenarios", ErrInput, path, err)
	}
	defer f.Close()
	var sections []rawSection
	ids := map[string]bool{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if sectionRe.MatchString(line) {
			sections = append(sections, rawSection{title: line[3:]})
			continue
		}
		m := definedRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		title := ""
		if n := len(sections); n > 0 {
			title = sections[n-1].title
		} else {
			sections = append(sections, rawSection{})
		}
		if seen[title+"\t"+m[1]] {
			continue
		}
		seen[title+"\t"+m[1]] = true
		ids[m[1]] = true
		sections[len(sections)-1].ids = append(sections[len(sections)-1].ids, m[1])
	}
	if err := sc.Err(); err != nil {
		return nil, nil, fmt.Errorf("%w: reading %s: %w", ErrInput, path, err)
	}
	return sections, ids, nil
}

func scanTests(dirs []string) (map[string]bool, error) {
	cited := map[string]bool{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case skipVendor, skipTestdata, skipGit:
					if p != dir {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !strings.HasSuffix(p, testFileSuffix) {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, m := range citedRe.FindAll(b, -1) {
				for _, id := range idRe.FindAll(m, -1) {
					cited[string(id)] = true
				}
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("%w: scanning %s: %w; pass the Go source directories to scan", ErrInput, dir, err)
		}
	}
	return cited, nil
}

// readMarks reads "ID<TAB>reason" lines; blank lines and # comments are skipped. An empty path means no marks.
func readMarks(path string, defined, cited map[string]bool) (map[string]bool, error) {
	marks := map[string]bool{}
	if path == "" {
		return marks, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read %s: %w", ErrInput, path, err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		id, reason, _ := strings.Cut(line, "\t")
		switch {
		case !defined[id]:
			return nil, fmt.Errorf("%w: %s marks %s, which the scenarios file does not define; remove the line", ErrBadMark, path, id)
		case cited[id]:
			return nil, fmt.Errorf("%w: %s marks %s, which has a test; remove the line", ErrBadMark, path, id)
		case strings.TrimSpace(reason) == "":
			return nil, fmt.Errorf("%w: %s marks %s without a reason; write ID<TAB>reason", ErrBadMark, path, id)
		case marks[id]:
			return nil, fmt.Errorf("%w: %s marks %s twice; keep one line", ErrBadMark, path, id)
		}
		marks[id] = true
	}
	return marks, nil
}
