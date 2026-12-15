package pathglob_test

import (
	"errors"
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
