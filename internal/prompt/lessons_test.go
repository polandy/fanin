package prompt

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// The cause keys the prompt tests render with.
const (
	causeLint  = "lint"
	causeOrder = "commit-order"
)

func shippedLine(t *testing.T, cause string) string {
	t.Helper()
	line, err := LessonLine(cause)
	if err != nil {
		t.Fatal(err)
	}
	return line
}

// TestRC3LessonLines: every shipped lesson is one imperative line without task ids, PR numbers or dates; infra,
// other and a malformed key have none (SCENARIOS RC-3).
func TestRC3LessonLines(t *testing.T) {
	files, err := fs.ReadDir(templates, templateDir+"/"+lessonsDir)
	if err != nil || len(files) == 0 {
		t.Fatalf("lesson templates = %v, %v; want the shipped files", files, err)
	}
	for _, f := range files {
		cause := strings.TrimSuffix(f.Name(), ".md")
		t.Run(cause, func(t *testing.T) {
			line := shippedLine(t, cause)
			if line == "" || strings.Contains(line, "\n") || len([]rune(line)) > MaxLessonLine {
				t.Errorf("line %q: want one non-empty line of at most %d runes", line, MaxLessonLine)
			}
			if !strings.Contains(line, "because") {
				t.Errorf("line %q has no clause of why", line)
			}
			for _, banned := range []string{"#", "fanin-", "2026", "{{"} {
				if strings.Contains(line, banned) {
					t.Errorf("line %q contains %q", line, banned)
				}
			}
		})
	}
	t.Run("RC-4_infra_other_and_bad_keys_have_no_line", func(t *testing.T) {
		for _, c := range []string{"infra", "other", "bogus", "../worker-oc", ""} {
			if _, err := LessonLine(c); !errors.Is(err, ErrTemplate) {
				t.Errorf("LessonLine(%q) error = %v, want ErrTemplate", c, err)
			}
		}
	})
}

// TestRC5LessonsSection renders the checklist in the worker prompt and nudge-fix, capped, and nowhere without
// lessons (SCENARIOS RC-5).
func TestRC5LessonsSection(t *testing.T) {
	lessons := []Lesson{{Cause: causeLint, Count: 4, Line: shippedLine(t, causeLint)},
		{Cause: causeOrder, Count: 2, Line: shippedLine(t, causeOrder)}}
	for _, tc := range []struct {
		name, golden string
		render       func(Vars) (string, error)
	}{
		{"RC-5_worker_prompt", "worker-lessons", func(v Vars) (string, error) { return RenderWorker(Facts{Explicit: true}, v) }},
		{"RC-5_nudge_fix", "nudge-fix-lessons", func(v Vars) (string, error) { return Render(NudgeFix, v) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := vars
			v.RedCauses = lessons
			got, err := tc.render(v)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", tc.golden+".golden.md")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden: %v (run go test ./internal/prompt -update)", err)
			}
			if d := cmp.Diff(string(want), got); d != "" {
				t.Errorf("differs from golden (-want +got):\n%s", d)
			}
			plain, err := tc.render(vars)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(plain, "Recent red causes") {
				t.Errorf("no lessons, still a section:\n%s", plain)
			}
		})
	}
	t.Run("RC-5_nudge_fix_never_mentions_done_pr", func(t *testing.T) {
		v := vars
		v.RedCauses = lessons
		if out := mustRender(t, NudgeFix, v); strings.Contains(out, "done_pr") {
			t.Errorf("nudge-fix names done_pr:\n%s", out)
		}
	})
	t.Run("RC-5_section_is_capped", func(t *testing.T) {
		long := strings.Repeat("Keep every line short because the section is capped. ", 3)
		var many []Lesson
		for range MaxLessons + 4 {
			many = append(many, Lesson{Cause: causeLint, Count: 1, Line: long + strings.Repeat("x", 2*MaxLessonLine)})
		}
		v := vars
		v.RedCauses = many
		out := mustRender(t, Worker, v)
		_, section, ok := strings.Cut(out, LessonsHeading)
		if !ok {
			t.Fatalf("no section:\n%s", out)
		}
		if n := strings.Count(section, "\n- "); n > MaxLessons || n == 0 {
			t.Errorf("section has %d lines, want 1 to %d", n, MaxLessons)
		}
		if section = strings.TrimPrefix(section, "\n"); len(section) > MaxLessonsBytes {
			t.Errorf("section is %d bytes, want at most %d", len(section), MaxLessonsBytes)
		}
		if !strings.Contains(section, lessonCut+"\n") {
			t.Errorf("a long rule is not cut:\n%s", section)
		}
	})
	t.Run("RC-5_lesson_lines_are_not_expanded", func(t *testing.T) {
		v := vars
		v.RedCauses = []Lesson{{Cause: causeLint, Count: 1, Line: "use {{HINT}} and {{INCLUDE:status-line}}"}}
		if out := mustRender(t, Worker, v); !strings.Contains(out, v.RedCauses[0].Line) {
			t.Errorf("lesson line altered:\n%s", out)
		}
	})
}

// TestRC12MemorySection renders the lessons memory right after the red-cause checklist in the worker prompt and
// nudge-fix, and the fix nudge asks for the Lessons section in the format the parser reads (SCENARIOS RC-7, RC-12).
func TestRC12MemorySection(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	memory := learn.Section([]model.LearnEntry{
		{ID: 1, Cause: model.RedCoverage, Rule: "Cover every new branch with a test before you push.",
			Why: "The coverage ratchet fails CI below its floor.", Check: "make cover", TaskID: "fanin-7", PR: 12,
			MergedAt: at, Hits: 3, LastHit: at},
		{ID: 2, Cause: model.RedLint, Rule: "Wrap errors with %w.", Why: "errorlint flags %v on an error.",
			Trigger: "non-wrapping format verb for fmt.Errorf", Bad: `fmt.Errorf("read: %v", err)`,
			Good: `fmt.Errorf("read: %w", err)`, Check: "golangci-lint run", TaskID: "fanin-9", PR: 15,
			MergedAt: at, Hits: 1, LastHit: at},
	})
	for _, tc := range []struct {
		name, golden string
		render       func(Vars) (string, error)
	}{
		{"RC-12_worker_prompt", "worker-memory", func(v Vars) (string, error) { return RenderWorker(Facts{Explicit: true}, v) }},
		{"RC-12_nudge_fix", "nudge-fix-memory", func(v Vars) (string, error) { return Render(NudgeFix, v) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := vars
			v.RedCauses = []Lesson{{Cause: causeLint, Count: 4, Line: shippedLine(t, causeLint)}}
			v.Memory = memory
			got, err := tc.render(v)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", tc.golden+".golden.md")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden: %v (run go test ./internal/prompt -update)", err)
			}
			if d := cmp.Diff(string(want), got); d != "" {
				t.Errorf("differs from golden (-want +got):\n%s", d)
			}
			red, mem := strings.Index(got, "Recent red causes"), strings.Index(got, learn.Heading)
			if red < 0 || mem < red {
				t.Errorf("memory at %d, red causes at %d; want the memory right after the checklist", mem, red)
			}
		})
	}
	t.Run("RC-7_fix_nudge_names_every_lesson_cause_and_field", func(t *testing.T) {
		out := mustRender(t, NudgeFix, vars)
		for _, c := range model.LessonCauses {
			if !strings.Contains(out, string(c)) {
				t.Errorf("fix nudge lacks cause %q", c)
			}
		}
		for _, k := range []string{"## Lessons", "cause:", "rule:", "why:", "check:", "trigger:", "bad:", "good:"} {
			if !strings.Contains(out, k) {
				t.Errorf("fix nudge lacks %q", k)
			}
		}
	})
	t.Run("RC-7_the_format_in_the_fix_nudge_parses", func(t *testing.T) {
		out := mustRender(t, NudgeFix, vars)
		body := strings.ReplaceAll(out, "<one of lint, test, coverage, scope, commit-order, screenshots, e2e, conflict, review, verify>", "lint")
		if got, bad := learn.Parse(body); len(got) != 1 || bad != 0 {
			t.Errorf("Parse(nudge format) = %+v, %d malformed; want one lesson", got, bad)
		}
	})
	t.Run("RC-12_no_memory_no_section", func(t *testing.T) {
		if out := mustRender(t, Worker, vars); strings.Contains(out, learn.Heading) {
			t.Errorf("no memory, still a section:\n%s", out)
		}
	})
}
