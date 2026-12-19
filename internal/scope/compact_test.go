package scope

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	readme = "README.md"
	gomod  = "go.mod"
	xGo    = "a/x.go"
)

// singles returns n files each in a directory of its own, so none can be compacted.
func singles(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("pkg%02d/f.go", i)
	}
	return out
}

func concat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// see SCENARIOS SC-10
func TestMerge(t *testing.T) {
	t.Run("SC-10_11_plus_11_entries_compact_by_basename_prefix_within_the_cap", func(t *testing.T) {
		allowed := []string{"docs/dev/spec/owner.md", "docs/dev/spec/gate.md", "docs/dev/scenarios/SC-task-scope.md",
			"cmd/fanin/cmd_task_scope.go", "cmd/fanin/cmd_task_scope_test.go", "internal/owner/scope.go",
			"internal/owner/scope_test.go", "internal/scope/widen.go", "internal/scope/widen_test.go", readme,
			gomod}
		add := []string{"internal/api/owner_routes.go", "internal/api/owner_routes_test.go",
			"internal/api/wire/wire.go", "internal/sched/scope_widen.go", "internal/sched/scope_widen_test.go",
			"docs/dev/spec/api.md", "docs/dev/spec/model.md", "internal/model/owner.go",
			"internal/model/owner_test.go", "internal/prompt/prompt.go", "LICENSE"}
		got, err := Merge(allowed, add, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"docs/dev/spec/owner.md", "docs/dev/spec/gate.md", "docs/dev/scenarios/SC-task-scope.md",
			"cmd/fanin/cmd*.go", "internal/owner/scope*.go", "internal/scope/widen*.go", readme, gomod,
			"internal/api/owner*.go", "internal/api/wire/wire.go", "internal/sched/scope*.go",
			"docs/dev/spec/api.md", "docs/dev/spec/model.md", "internal/model/owner*.go",
			"internal/prompt/prompt.go", "LICENSE"}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("merged (-want +got):\n%s", d)
		}
		if len(got) > MaxPaths {
			t.Errorf("%d entries, want at most %d", len(got), MaxPaths)
		}
	})

	t.Run("SC-10_files_of_one_directory_become_dir_star_ext_when_prefixes_do_not_help", func(t *testing.T) {
		var allowed, add []string
		for i := range 10 {
			allowed = append(allowed, fmt.Sprintf("docs/dev/doc%d.md", i))
		}
		for i := range 11 {
			add = append(add, fmt.Sprintf("docs/dev/new%d.md", i))
		}
		got, err := Merge(allowed, append(add, "main.go"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{"docs/dev/*.md", "main.go"}, got); d != "" {
			t.Errorf("merged (-want +got):\n%s", d)
		}
	})

	t.Run("SC-10_a_list_within_the_cap_is_not_compacted", func(t *testing.T) {
		got, err := Merge([]string{xGo}, []string{"a/x_test.go", xGo}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{xGo, "a/x_test.go"}, got); d != "" {
			t.Errorf("merged (-want +got):\n%s", d)
		}
	})

	t.Run("SC-10_entries_that_cannot_compact_under_the_cap_are_an_error", func(t *testing.T) {
		_, err := Merge(singles(11), singles(22)[11:], nil)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Merge = %v, want %v", err, ErrInvalid)
		}
	})

	t.Run("SC-10_a_widen_of_11_files_onto_18_entries_is_accepted_within_the_cap_and_has_no_brace_glob", func(t *testing.T) {
		allowed := singles(18)
		var add []string
		for i := range 11 {
			add = append(add, fmt.Sprintf("internal/deep/sub%02d/f.go", i))
		}
		got, err := Merge(allowed, add, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > MaxPaths {
			t.Errorf("%d entries, want at most %d: %v", len(got), MaxPaths, got)
		}
		for _, g := range got {
			if strings.ContainsAny(g, "{}") {
				t.Errorf("entry %q is a brace glob", g)
			}
		}
		if !slices.Contains(got, "internal/deep/**") {
			t.Errorf("merged %v lacks internal/deep/**", got)
		}
		if outside := Outside(got, concat(allowed, add)); len(outside) > 0 {
			t.Errorf("compacted list no longer covers %v", outside)
		}
	})

	t.Run("SC-10_compaction_never_globs_a_guarded_or_workflow_path", func(t *testing.T) {
		guarded := []string{"scripts/check-a.sh", "scripts/check-b.sh", "quality/a.yml", "quality/b.yml",
			".github/workflows/ci.yml", ".github/workflows/release.yml"}
		plain := []string{"docs/x.md", "docs/y.md", "docs/z.md"}
		got, err := Merge(concat(singles(13), guarded), plain, []string{"quality/**"})
		if err != nil {
			t.Fatal(err)
		}
		want := concat(singles(13), guarded, []string{"docs/*.md"})
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("merged (-want +got):\n%s", d)
		}
	})

	t.Run("SC-10_guarded_files_alone_over_the_cap_are_an_error_not_a_glob", func(t *testing.T) {
		var add []string
		for i := range 21 {
			add = append(add, fmt.Sprintf("quality/f%02d.yml", i))
		}
		got, err := Merge(nil, add, []string{"quality/**"})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Merge = %v (%d entries), want %v", err, len(got), ErrInvalid)
		}
	})
}

// see SCENARIOS SC-10
func TestCheckWidenCompacts(t *testing.T) {
	t.Run("SC-10_the_entry_cap_counts_the_compacted_list", func(t *testing.T) {
		f := WidenFacts{Enabled: true, Allowed: singles(19), Paths: []string{"docs/a.md", "docs/b.md", "docs/c.md"}}
		if got := CheckWiden(f); got != "" {
			t.Errorf("CheckWiden = %q, want none", got)
		}
	})
	t.Run("SC-10_a_list_that_cannot_compact_keeps_the_entry_cap_refusal", func(t *testing.T) {
		f := WidenFacts{Enabled: true, Allowed: singles(19), Paths: []string{"docs/a.md", readme, gomod}}
		if got := CheckWiden(f); got != RefusedEntryCap {
			t.Errorf("CheckWiden = %q, want %q", got, RefusedEntryCap)
		}
	})
}
