package loosen_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/loosen"
)

const suppressions = "web/eslint-suppressions.json"

// TestQL6IsSuppressions: the base name alone decides whether a file is a suppression list (QL-6).
func TestQL6IsSuppressions(t *testing.T) {
	for file, want := range map[string]bool{
		"eslint-suppressions.json":     true,
		suppressions:                   true,
		"suppressions.json":            true,
		"suppressions.json/readme.md":  false,
		"eslint-suppressions.json.bak": false,
		"quality/baseline.json":        false,
	} {
		if got := loosen.IsSuppressions(file); got != want {
			t.Errorf("IsSuppressions(%q) = %v, want %v", file, got, want)
		}
	}
}

// TestQL6Suppressions: only a new entry or a higher count loosens a suppression list (QL-6).
func TestQL6Suppressions(t *testing.T) {
	const two = `{"a.ts":{"no-undef":{"count":3},"no-var":{"count":2}},"b.ts":{"no-undef":{"count":1}}}`
	added := func(line string) loosen.Finding {
		return loosen.Finding{File: suppressions, Kind: loosen.ExceptionAdded, Line: line}
	}
	tests := []struct {
		name          string
		before, after []byte
		want          []loosen.Finding
	}{
		{"unchanged", []byte(two), []byte(two), nil},
		{"file_removed", []byte(two), []byte(`{"a.ts":{"no-undef":{"count":3},"no-var":{"count":2}}}`), nil},
		{"rule_removed", []byte(two), []byte(`{"a.ts":{"no-undef":{"count":3}},"b.ts":{"no-undef":{"count":1}}}`), nil},
		{"count_down", []byte(two),
			[]byte(`{"a.ts":{"no-undef":{"count":1},"no-var":{"count":2}},"b.ts":{"no-undef":{"count":1}}}`), nil},
		{"list_emptied", []byte(two), []byte("{}\n"), nil},
		{"list_deleted", []byte(two), nil, nil},
		{"broken_list_deleted", []byte("{"), nil, nil},
		{"new_file", []byte(`{"a.ts":{"no-undef":{"count":3}}}`),
			[]byte(`{"a.ts":{"no-undef":{"count":3}},"c.ts":{"no-var":{"count":4}}}`),
			[]loosen.Finding{added(`"c.ts" "no-var": count 0 -> 4`)}},
		{"new_rule", []byte(`{"a.ts":{"no-undef":{"count":3}}}`),
			[]byte(`{"a.ts":{"no-undef":{"count":3},"no-var":{"count":4}}}`),
			[]loosen.Finding{added(`"a.ts" "no-var": count 0 -> 4`)}},
		{"new_rule_count_zero", []byte(`{}`), []byte(`{"a.ts":{"no-var":{"count":0}}}`),
			[]loosen.Finding{added(`"a.ts" "no-var": count 0 -> 0`)}},
		{"count_up", []byte(`{"a.ts":{"no-undef":{"count":3}}}`), []byte(`{"a.ts":{"no-undef":{"count":5}}}`),
			[]loosen.Finding{{File: suppressions, Kind: loosen.BaselineUp, Line: `"a.ts" "no-undef": count 3 -> 5`}}},
		{"removal_with_new_entry", []byte(two),
			[]byte(`{"b.ts":{"no-undef":{"count":1}},"c.ts":{"no-undef":{"count":1}}}`),
			[]loosen.Finding{added(`"c.ts" "no-undef": count 0 -> 1`)}},
		{"renamed_source_file", []byte(`{"a.ts":{"no-undef":{"count":3}}}`), []byte(`{"z.ts":{"no-undef":{"count":3}}}`),
			[]loosen.Finding{added(`"z.ts" "no-undef": count 0 -> 3`)}},
		// Only lines are removed here, yet the rule of b.ts now stands under a.ts.
		{"shifted_hunk", []byte("{\n\"a.ts\": {\n\"r1\": {\"count\": 1}\n},\n\"b.ts\": {\n\"r2\": {\"count\": 2}\n}\n}\n"),
			[]byte("{\n\"a.ts\": {\n\"r2\": {\"count\": 2}\n}\n}\n"),
			[]loosen.Finding{added(`"a.ts" "r2": count 0 -> 2`)}},
		{"new_list", nil, []byte(`{"a.ts":{"r1":{"count":1},"r2":{"count":2}}}`),
			[]loosen.Finding{added(`"a.ts" "r1": count 0 -> 1`), added(`"a.ts" "r2": count 0 -> 2`)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, loosen.Suppressions(suppressions, tc.before, tc.after)); diff != "" {
				t.Fatalf("findings (-want +got):\n%s", diff)
			}
		})
	}
}

// TestQL6SuppressionsUnreadable: a list fanin cannot read exactly gives one ambiguous finding, on either side (QL-6).
func TestQL6SuppressionsUnreadable(t *testing.T) {
	const good = `{"a.ts":{"r":{"count":1}}}`
	for name, bad := range map[string]string{
		"empty_file":           ``,
		"truncated":            `{"a.ts":{"r":{"count":1}}`,
		"trailing_data":        good + `{}`,
		"trailing_garbage":     good + `x`,
		"top_level_null":       `null`,
		"top_level_array":      `[]`,
		"file_not_an_object":   `{"a.ts":3}`,
		"rule_not_an_object":   `{"a.ts":{"r":1}}`,
		"missing_comma":        `{"a.ts":{} "b.ts":{}}`,
		"duplicate_file":       `{"a.ts":{"r":{"count":1}},"a.ts":{}}`,
		"duplicate_rule":       `{"a.ts":{"r":{"count":9},"r":{"count":1}}}`,
		"duplicate_count":      `{"a.ts":{"r":{"count":9,"count":1}}}`,
		"unknown_field":        `{"a.ts":{"r":{"count":1,"off":true}}}`,
		"count_in_other_case":  `{"a.ts":{"r":{"Count":1}}}`,
		"count_missing":        `{"a.ts":{"r":{}}}`,
		"count_negative":       `{"a.ts":{"r":{"count":-1}}}`,
		"count_fraction":       `{"a.ts":{"r":{"count":1.5}}}`,
		"count_string":         `{"a.ts":{"r":{"count":"1"}}}`,
		"count_null":           `{"a.ts":{"r":{"count":null}}}`,
		"count_object":         `{"a.ts":{"r":{"count":{}}}}`,
		"count_too_large":      `{"a.ts":{"r":{"count":99999999999999999999}}}`,
		"key_not_valid_utf8":   "{\"a\xff.ts\":{\"r\":{\"count\":1}}}",
		"key_with_a_surrogate": `{"a\ud800.ts":{"r":{"count":1}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := loosen.Suppressions(suppressions, []byte(good), []byte(bad))
			if diff := cmp.Diff([]loosen.Kind{loosen.Ambiguous}, kinds(got)); diff != "" {
				t.Errorf("after: kinds (-want +got):\n%s", diff)
			}
			if bad == "" {
				return
			}
			got = loosen.Suppressions(suppressions, []byte(bad), []byte(good))
			if diff := cmp.Diff([]loosen.Kind{loosen.Ambiguous}, kinds(got)); diff != "" {
				t.Errorf("before: kinds (-want +got):\n%s", diff)
			}
		})
	}
}
