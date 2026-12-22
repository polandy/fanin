package pathglob_test

import (
	"testing"

	"github.com/polandy/fanin/internal/pathglob"
)

// see SCENARIOS SC-37
func TestIntersectsSC37(t *testing.T) {
	const (
		testdata    = "cmd/**/testdata/**"
		schemaGlob  = "config/schema/**"
		internalDir = "internal/"
	)
	cases := []struct {
		a, b string
		want bool
	}{
		{testdata, "cmd/fanin/testdata/x.golden", true},
		{testdata, "cmd/fanind/required.go", false},
		{testdata, "cmd/fanin/*.go", false},
		{testdata, "**/testdata/**", true},
		{schemaGlob, "config/schema/settings.schema.json", true},
		{schemaGlob, "config/", true},
		{schemaGlob, internalDir, false},
		{"**/*_test.go", ".github/workflows/", true},
		{"cmd/**/*_integration_test.go", "cmd/*/main.go", false},
		{"cmd/a*c.go", "cmd/*b*.go", true},
		{"cmd/a*.go", "cmd/b*.go", false},
		{"cmd/a*.go", "cmd/a*.md", false},
		{"cmd/[ab]x", "cmd/*x", true},
		{"scripts/*", "scripts/check-*", true},
		{"scripts/", "scripts", true},
		{"scripts/*", "scripts/sub/x", false},
		{`docs/\[id\].md`, "docs/[id].md", true},
	}
	for _, c := range cases {
		if got := pathglob.Intersects(c.a, c.b); got != c.want {
			t.Errorf("Intersects(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
		if got := pathglob.Intersects(c.b, c.a); got != c.want {
			t.Errorf("Intersects(%q, %q) = %v, want %v", c.b, c.a, got, c.want)
		}
	}
}
