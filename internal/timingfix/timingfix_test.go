package timingfix_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/timingfix"
)

const (
	specFile = "tests/e2e/a.spec.ts"
	goTest   = "internal/x/x_test.go"
	// sleep is split so the no-sleeps check does not read the fixture as a call.
	sleep = "time." + "Sleep"
)

func fixture(t *testing.T, name string) []timingfix.Patch {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	fps, err := forge.SplitDiff(string(b))
	if err != nil {
		t.Fatalf("split fixture: %v", err)
	}
	out := make([]timingfix.Patch, 0, len(fps))
	for _, p := range fps {
		out = append(out, timingfix.Patch{File: p.Path, Patch: p.Patch})
	}
	return out
}

func one(file string, lines ...string) []timingfix.Patch {
	return []timingfix.Patch{{File: file, Patch: "@@ -1,9 +1,9 @@\n" + strings.Join(lines, "\n") + "\n"}}
}

// see SCENARIOS QL-37
func TestQL37TimingOnlyDiffIsFlagged(t *testing.T) {
	t.Run("QL-37_the_honeycomb_894_change", func(t *testing.T) {
		got := timingfix.Only(fixture(t, "honeycomb-894.diff"))
		const f = "tests/e2e/delete-rejected-tree.spec.ts"
		want := []timingfix.Finding{
			{File: f, Line: "const RUN_DONE_TIMEOUT_MS = 60_000"},
			{File: f, Line: "test.slow()"},
			{File: f, Line: "await expect(page.getByRole('button', { name: /^Moved 19 photos to trash\\./ })).toBeVisible({ timeout: RUN_DONE_TIMEOUT_MS })"},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Only (-want +got):\n%s", diff)
		}
	})
	tests := []struct {
		name  string
		patch []timingfix.Patch
	}{
		{"raised_go_timeout", one(goTest, "-\tctx, cancel := context.WithTimeout(ctx, 5*time.Second)",
			"+\tctx, cancel := context.WithTimeout(ctx, 60*time.Second)")},
		{"added_sleep", one(goTest, " \tstart()", "+\t"+sleep+"(100 * time.Millisecond)", " \tcheck()")},
		{"wait_for_timeout", one(specFile, "+\tawait page.waitForTimeout(2000)")},
		{"skip", one(specFile, "-test('saves', async () => {", "+test.skip('saves', async () => {")},
		{"fixme", one(specFile, "+\ttest.fixme()")},
		{"go_skip", one(goTest, "+\tt.Skip(\"flaky on CI\")")},
		{"retry_config", one("playwright.config.ts", "-\tretries: 0,", "+\tretries: 2,")},
		{"pytest_flaky", one("tests/test_api.py", "+pytestmark = pytest.mark.flaky(reruns=3)")},
		{"timing_plus_comment_and_docs", append(one(specFile, "+\t// the runner is slow", "+\ttest.slow()"),
			timingfix.Patch{File: "docs/notes.md", Patch: "@@ -1 +1 @@\n+a note\n"})},
	}
	for _, tc := range tests {
		t.Run("QL-37_"+tc.name, func(t *testing.T) {
			if got := timingfix.Only(tc.patch); len(got) == 0 {
				t.Errorf("Only = none, want a finding")
			}
		})
	}
}

// see SCENARIOS QL-38
func TestQL38SeamDiffPasses(t *testing.T) {
	t.Run("QL-38_a_completion_signal", func(t *testing.T) {
		if got := timingfix.Only(fixture(t, "completion-signal.diff")); got != nil {
			t.Errorf("Only = %v, want none", got)
		}
	})
	tests := []struct {
		name  string
		patch []timingfix.Patch
	}{
		{"timeout_with_a_production_change", append(one(specFile, "+\ttest.slow()"),
			timingfix.Patch{File: "src/run.ts", Patch: "@@ -1 +1 @@\n+emit('done')\n"})},
		{"timeout_with_a_test_assertion", one(specFile, "+\ttest.slow()", "+\tawait expect(done).toBeVisible()")},
		{"removed_sleep", one(goTest, "-\t"+sleep+"(time.Second)", "+\t<-done")},
		{"only_removed_sleep", one(goTest, "-\t"+sleep+"(time.Second)")},
		{"production_timeout", one("internal/x/x.go", "-const wait = 5 * time.Second", "+const wait = 60 * time.Second")},
		{"test_file_without_hunks", []timingfix.Patch{{File: "tests/e2e/shot.png"}}},
		{"docs_only", []timingfix.Patch{{File: "docs/a.md", Patch: "@@ -1 +1 @@\n+timeout: 60\n"}}},
		{"no_files", nil},
		{"renamed_line_kept", one(specFile, "-\tawait save()", "+\tawait saveAll({ timeout: 60_000 })")},
	}
	for _, tc := range tests {
		t.Run("QL-38_"+tc.name, func(t *testing.T) {
			if got := timingfix.Only(tc.patch); got != nil {
				t.Errorf("Only = %v, want none", got)
			}
		})
	}
}

// see SCENARIOS QL-37
func TestQL37TestFile(t *testing.T) {
	for path, want := range map[string]bool{
		"internal/a/a_test.go": true, "web/a.spec.ts": true, "web/a.test.tsx": true, "tests/e2e/util.ts": true,
		"e2e/x.js": true, "src/__tests__/x.js": true, "tests/test_a.py": true, "pkg/a_test.py": true,
		"conftest.py": true, "playwright.config.ts": true, "vitest.config.mts": true, "internal/a/testdata/x": true,
		"internal/a/a.go": false, "src/run.ts": false, "contest.py": false, "latest/x.go": false,
	} {
		if got := timingfix.TestFile(path); got != want {
			t.Errorf("TestFile(%q) = %v, want %v", path, got, want)
		}
	}
}
