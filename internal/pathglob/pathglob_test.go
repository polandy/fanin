package pathglob_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/pathglob"
)

func TestValidateSC1(t *testing.T) {
	many := make([]string, pathglob.MaxPaths+1)
	for i := range many {
		many[i] = "a.go"
	}
	tests := []struct {
		name  string
		paths []string
		ok    bool
	}{
		{"none", nil, true},
		{"files, dirs and globs", []string{"internal/scope/", "docs/**", "cmd/fanin/*.go", `docs/\[id\].md`}, true},
		{"too many", many, false},
		{"blank", []string{"  "}, false},
		{"control", []string{"a\x00.go"}, false},
		{"absolute", []string{"/etc/passwd"}, false},
		{"backslash", []string{`internal\a.go`}, false},
		{"drive", []string{"c:a.go"}, false},
		{"dot dot", []string{"internal/../../a.go"}, false},
		{"bad glob", []string{"internal/[a.go"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pathglob.Validate(tt.paths)
			if tt.ok && err != nil {
				t.Fatalf("Validate(%q) = %v, want nil", tt.paths, err)
			}
			if !tt.ok && !errors.Is(err, pathglob.ErrInvalid) {
				t.Fatalf("Validate(%q) = %v, want ErrInvalid", tt.paths, err)
			}
		})
	}
}

// anyDepth is a glob with a ** segment.
const anyDepth = "docs/**/x.md"

func TestMatchSC2(t *testing.T) {
	tests := []struct {
		pattern, file string
		want          bool
	}{
		{"internal/", "internal/a/b.go", true},
		{"internal/", "cmd/a.go", false},
		{"cmd/*.go", "cmd/a.go", true},
		{"cmd/*.go", "cmd/x/a.go", false},
		{anyDepth, "docs/x.md", true},
		{anyDepth, "docs/a/b/x.md", true},
		{anyDepth, "docs/a/y.md", false},
		{"a/b/c", "a/b", false},
		{"[", "[", false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+"_"+tt.file, func(t *testing.T) {
			if got := pathglob.Match(tt.pattern, tt.file); got != tt.want {
				t.Errorf("Match(%q, %q) = %v, want %v", tt.pattern, tt.file, got, tt.want)
			}
		})
	}
}

func TestUnescape(t *testing.T) {
	if got := pathglob.Unescape(`a\[b\]\*\?`); got != "a[b]*?" {
		t.Errorf("Unescape = %q, want %q", got, "a[b]*?")
	}
}

// see SCENARIOS SC-31
func TestExpandBracesSC31(t *testing.T) {
	many := "a/{" + strings.Repeat("x,", pathglob.MaxPaths) + "x}.go"
	tests := []struct {
		name, in string
		want     []string
		ok       bool
	}{
		{"no_brace_is_itself", "web/b.ts", []string{"web/b.ts"}, true},
		{"one_group", "docs/{a,b}.md", []string{"docs/a.md", "docs/b.md"}, true},
		{"two_groups", "t/{a,b}.{json,yaml}", []string{"t/a.json", "t/a.yaml", "t/b.json", "t/b.yaml"}, true},
		{"nested_is_dropped", "docs/{a,{b,c}}.md", nil, false},
		{"unclosed_is_dropped", "docs/{a,b.md", nil, false},
		{"stray_close_is_dropped", "docs/a}.md", nil, false},
		{"close_before_open_is_dropped", "docs/}{a,b}.md", nil, false},
		{"stray_close_after_a_group_is_dropped", "docs/{a,b}.md}", nil, false},
		{"more_than_max_paths_is_dropped", many, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := pathglob.ExpandBraces(tt.in)
			if ok != tt.ok || !slices.Equal(got, tt.want) {
				t.Errorf("ExpandBraces(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// Patterns the Covers test shares.
const (
	webGlob = "internal/api/web/**"
	aStar   = "a/*"
)

// see SCENARIOS CH-65: Covers holds when every file a glob may name also matches the pattern.
func TestCoversCH65(t *testing.T) {
	cases := []struct {
		pattern, glob string
		want          bool
	}{
		{webGlob, "internal/api/web/app.js", true},
		{webGlob, webGlob, true},
		{webGlob, "internal/api/web/*.js", true},
		{"internal/api/web/", "internal/api/web/x/", true},
		{webGlob, "internal/api/*.go", false},
		{webGlob, "internal/**", false},
		{"docs/**", "docs/user/operation.md", true},
		{"cmd/**/testdata/**", "cmd/fanin/testdata/a.golden", true},
		{"cmd/**/testdata/**", "cmd/fanin/main.go", false},
		{aStar, "a/**", false},
		{"a/*.js", "a/*", false},
		{aStar, "a/*.js", true},
	}
	for _, c := range cases {
		if got := pathglob.Covers(c.pattern, c.glob); got != c.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", c.pattern, c.glob, got, c.want)
		}
	}
}
