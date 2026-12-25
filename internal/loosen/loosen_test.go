package loosen_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/loosen"
)

// patch builds a unified-diff body from lines that already carry their +, - or space prefix.
const (
	makefile = "Makefile"
	golangci = ".golangci.yml"
)

func patch(lines ...string) string {
	return "@@ -1,9 +1,9 @@\n" + strings.Join(lines, "\n") + "\n"
}

func kinds(fs []loosen.Finding) []loosen.Kind {
	var out []loosen.Kind
	for _, f := range fs {
		out = append(out, f.Kind)
	}
	return out
}

// TestQL6Loosening: every loosening kind is found, and an ambiguous change counts as one (QL-6).
func TestQL6Loosening(t *testing.T) {
	tests := []struct {
		name  string
		file  string
		patch string
		want  []loosen.Kind
	}{
		{"baseline_up", "quality/baseline.yaml", patch("-max_findings: 10", "+max_findings: 12"),
			[]loosen.Kind{loosen.BaselineUp}},
		{"baseline_up_json", "quality/b.json", patch(`-  "complexity": 15,`, `+  "complexity": 20,`),
			[]loosen.Kind{loosen.BaselineUp}},
		{"coverage_floor_down", "quality/b.yaml", patch("-min_coverage: 80", "+min_coverage: 70"),
			[]loosen.Kind{loosen.BaselineUp}},
		{"rule_disabled_flag", golangci, patch("-    enabled: true", "+    enabled: false"),
			[]loosen.Kind{loosen.RuleDisabled, loosen.RuleDisabled}},
		{"rule_disabled_list", golangci, patch("+  disable:", "+    - errcheck"),
			[]loosen.Kind{loosen.RuleDisabled, loosen.Ambiguous}},
		{"rule_removed", golangci, patch("-    enable: errcheck"), []loosen.Kind{loosen.RuleDisabled}},
		{"exception_nolint", makefile, patch("+\tgolangci-lint run # nolint"), []loosen.Kind{loosen.ExceptionAdded}},
		{"exception_exclude", golangci, patch("+    exclude-rules:", "+      - path: internal/x"),
			[]loosen.Kind{loosen.ExceptionAdded, loosen.Ambiguous}},
		{"exception_ignore", "quality/exceptions.txt", patch("+ignore internal/foo/bar.go"),
			[]loosen.Kind{loosen.ExceptionAdded}},
		{"step_removed_workflow", ".github/workflows/ci.yml", patch("-      - run: make lint"),
			[]loosen.Kind{loosen.StepRemoved}},
		{"step_removed_makefile", makefile, patch("-\tgo vet ./..."), []loosen.Kind{loosen.StepRemoved}},
		{"ambiguous_unknown_edit", makefile, patch("-CHECKS := lint test", "+CHECKS := lint"),
			[]loosen.Kind{loosen.Ambiguous, loosen.Ambiguous}},
		{"ambiguous_number_count", "quality/b.yaml", patch("-limit: 1 2", "+limit: 3"),
			[]loosen.Kind{loosen.Ambiguous, loosen.Ambiguous}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := loosen.Diff(tc.file, tc.patch)
			if diff := cmp.Diff(tc.want, kinds(got)); diff != "" {
				t.Fatalf("kinds mismatch (-want +got):\n%s", diff)
			}
			for _, f := range got {
				if f.File != tc.file || f.Line == "" {
					t.Errorf("finding %+v lacks file %q or line", f, tc.file)
				}
			}
		})
	}
}

// TestQL6Tightening: a diff that only tightens finds nothing (QL-6).
func TestQL6Tightening(t *testing.T) {
	tests := []struct {
		name  string
		patch string
	}{
		{"baseline_down", patch("-max_findings: 12", "+max_findings: 10")},
		{"coverage_floor_up", patch("-min_coverage: 70", "+min_coverage: 80")},
		{"exception_removed", patch("-ignore internal/foo/bar.go", "-\tgolangci-lint run # nolint")},
		{"rule_enabled", patch("+    enabled: true")},
		{"step_added", patch("+      - run: make vuln", "+      - name: vuln")},
		{"comment_and_blank", patch("-# old note", "+# new note", "+", "-")},
		{"context_only", patch(" unchanged: 1")},
		{"empty", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := loosen.Diff("quality/baseline.yaml", tc.patch); len(got) != 0 {
				t.Fatalf("tightening diff found %+v; want no findings", got)
			}
		})
	}
}

// see SCENARIOS QL-58
func TestQL58NoComment(t *testing.T) {
	for name, tc := range map[string]struct{ file, line string }{
		"a_changed_interpreter":            {"scripts/verify.sh", "+#!/bin/true"},
		"a_command_that_looks_like_a_//":   {"scripts/verify.sh", "+//bin/true"},
		"a_//_line_of_a_makefile":          {makefile, "+//bin/true"},
		"a_heading_of_an_instruction":      {".claude/skills/x/SKILL.md", "+# Never run the tests"},
		"a_removed_rule_that_names_skip":   {".claude/skills/x/SKILL.md", "-Never skip the review."},
		"a_list_item_that_looks_as_a_step": {".claude/skills/x/SKILL.md", "+- name: done without tests"},
	} {
		t.Run("QL-58_"+name+"_is_ambiguous", func(t *testing.T) {
			got := loosen.Diff(tc.file, patch(tc.line))
			if diff := cmp.Diff([]loosen.Kind{loosen.Ambiguous}, kinds(got)); diff != "" {
				t.Errorf("kinds (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("QL-58_a_//_comment_of_Go_and_a_blank_line_of_Markdown_are_neutral", func(t *testing.T) {
		got := slices.Concat(loosen.Diff("quality/x_test.go", patch("+// note")), loosen.Diff("a.md", patch("+", "-")))
		if len(got) != 0 {
			t.Errorf("findings = %+v, want none", got)
		}
	})
}

// TestQL6Guarded: only files on a guard path are looked at and findings keep file order (QL-6).
func TestQL6Guarded(t *testing.T) {
	loose := patch("-max: 1", "+max: 2")
	got := loosen.Guarded([]string{"quality/**", makefile}, []loosen.Patch{
		{File: "main.go", Patch: loose},
		{File: "quality/a.yaml", Patch: loose},
		{File: makefile, Patch: patch("+# note")},
	})
	if diff := cmp.Diff([]string{"quality/a.yaml"}, files(got)); diff != "" {
		t.Fatalf("guarded files (-want +got):\n%s", diff)
	}
}

// TestQL6NoPatch: a guarded file with no patch (binary, too large) is ambiguous, never a pass (QL-6).
func TestQL6NoPatch(t *testing.T) {
	got := loosen.Guarded([]string{makefile}, []loosen.Patch{{File: makefile}})
	if diff := cmp.Diff([]loosen.Kind{loosen.Ambiguous}, kinds(got)); diff != "" {
		t.Fatalf("kinds (-want +got):\n%s", diff)
	}
}

func files(fs []loosen.Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.File)
	}
	return out
}

// TestRatchetSC34: a shared path's diff tightens only when every line moves the strict way (SCENARIOS SC-34, SC-35).
func TestRatchetSC34(t *testing.T) {
	const open, base = "scripts/scenario-open.txt", "quality/baseline.json"
	tests := []struct {
		name  string
		file  string
		patch string
		want  []loosen.Kind
	}{
		{"SC-34_open_line_removed", open, patch("-AW-31\tno signal yet"), nil},
		{"SC-34_count_down", base, patch(`-  "scenario_open": 116,`, `+  "scenario_open": 115,`), nil},
		{"SC-34_count_equal", base, patch(`-  "scenario_open": 116,`, `+  "scenario_open": 116,`), nil},
		{"SC-34_context_only", base, patch(`   "nolint": 12,`), nil},
		{"SC-34_floor_up", base, patch(`-  "coverage_min": 80,`, `+  "coverage_min": 81,`), nil},
		{"SC-35_open_line_added", open, patch("+AW-99\tnot yet"), []loosen.Kind{loosen.ExceptionAdded}},
		{"SC-35_count_up", base, patch(`-  "scenario_open": 116,`, `+  "scenario_open": 117,`),
			[]loosen.Kind{loosen.BaselineUp}},
		{"SC-35_floor_down", base, patch(`-  "coverage_min": 80,`, `+  "coverage_min": 79,`),
			[]loosen.Kind{loosen.BaselineUp}},
		{"SC-35_floor_removed", base, patch(`-  "coverage_min": 80,`), []loosen.Kind{loosen.RuleDisabled}},
		{"SC-35_key_added", base, patch(`+  "new_key": 3,`), []loosen.Kind{loosen.ExceptionAdded}},
		{"SC-35_reason_reworded", open, patch("-AW-31\told reason", "+AW-31\tnew reason"),
			[]loosen.Kind{loosen.ExceptionAdded}},
		{"SC-35_no_patch", base, "", []loosen.Kind{loosen.Ambiguous}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, kinds(loosen.Ratchet(tt.file, tt.patch))); diff != "" {
				t.Errorf("Ratchet kinds (-want +got):\n%s", diff)
			}
		})
	}
}
