package featuremap

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
)

const (
	featDir   = ".claude/skills/verify-app/features"
	fileA     = "a.md"
	loginForm = "web/login/form.ts"
	loginA    = "web/login/a.ts"
	readme    = "README.md"
)

func feat(name, file string, paths ...string) Feature {
	return Feature{Name: name, File: file, Paths: paths}
}

// TestLoadVF15 (see SCENARIOS VF-15): one Markdown file per feature, strict frontmatter, errors matched by sentinel.
func TestLoadVF15(t *testing.T) {
	good := "---\nname: login\npaths:\n  - web/login/**\n  - api/auth.go\n---\n# Login\nDrive it.\n"
	tests := []struct {
		name    string
		fsys    fs.FS
		dir     string
		want    []Feature
		wantErr error
	}{
		{
			name: "VF-15 parses name, paths and body",
			fsys: fstest.MapFS{"login.md": {Data: []byte(good)}, "notes.txt": {Data: []byte("x")}},
			dir:  featDir,
			want: []Feature{{Name: "login", File: featDir + "/login.md", Paths: []string{"web/login/**", "api/auth.go"},
				Body: "# Login\nDrive it.\n"}},
		},
		{
			name:    "VF-15 unreadable dir",
			fsys:    os.DirFS(filepath.Join(t.TempDir(), "missing")),
			dir:     featDir,
			wantErr: ErrUnreadable,
		},
		{
			name:    "VF-15 no frontmatter",
			fsys:    fstest.MapFS{fileA: {Data: []byte("# just text\n")}},
			dir:     featDir,
			wantErr: ErrInvalid,
		},
		{
			name:    "VF-15 unknown frontmatter key",
			fsys:    fstest.MapFS{fileA: {Data: []byte("---\nname: a\npaths: [x/]\nowner: me\n---\n")}},
			dir:     featDir,
			wantErr: ErrInvalid,
		},
		{
			name:    "VF-15 missing name",
			fsys:    fstest.MapFS{fileA: {Data: []byte("---\npaths: [x/]\n---\n")}},
			dir:     featDir,
			wantErr: ErrInvalid,
		},
		{
			name:    "VF-15 no paths",
			fsys:    fstest.MapFS{fileA: {Data: []byte("---\nname: a\n---\n")}},
			dir:     featDir,
			wantErr: ErrInvalid,
		},
		{
			name:    "VF-15 bad glob",
			fsys:    fstest.MapFS{fileA: {Data: []byte("---\nname: a\npaths: [/abs]\n---\n")}},
			dir:     featDir,
			wantErr: ErrInvalid,
		},
		{
			name: "VF-15 duplicate name",
			fsys: fstest.MapFS{
				fileA:  {Data: []byte("---\nname: a\npaths: [x/]\n---\n")},
				"b.md": {Data: []byte("---\nname: a\npaths: [y/]\n---\n")},
			},
			dir:     featDir,
			wantErr: ErrDuplicate,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Load(tc.fsys, tc.dir)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Load error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("features (-want +got):\n%s", d)
			}
		})
	}
}

// TestLoadNamesFileAndKeyVF15 (see SCENARIOS VF-15): the error names the file and the key.
func TestLoadNamesFileAndKeyVF15(t *testing.T) {
	fsys := fstest.MapFS{fileA: {Data: []byte("---\nname: a\npaths: [x/]\nowner: me\n---\n")}}
	_, err := Load(fsys, featDir)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, s := range []string{featDir + "/a.md", "owner"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
}

// TestSelectVF16 (see SCENARIOS VF-16): docs-only skips, unclear selects all, skill-only is exempt.
func TestSelectVF16(t *testing.T) {
	login := feat("login", featDir+"/login.md", "web/login/**")
	pay := feat("pay", featDir+"/pay.md", "api/pay/", "web/pay/*.ts")
	all := []Feature{login, pay}
	tests := []struct {
		name  string
		files []string
		feats []Feature
		want  Selection
	}{
		{"VF-16 one feature by glob", []string{loginForm}, all, Selection{Mode: Run, Features: []Feature{login}}},
		{"VF-16 two features keep map order", []string{"web/pay/a.ts", "web/login/b.ts"}, all,
			Selection{Mode: Run, Features: []Feature{login, pay}}},
		{"VF-16 unmatched code file selects all", []string{loginForm, "cmd/main.go"}, all,
			Selection{Mode: Run, Features: all}},
		{"VF-16 only unmatched code selects all", []string{"cmd/main.go"}, all, Selection{Mode: Run, Features: all}},
		{"VF-16 docs-only skips", []string{"docs/a.md", readme}, all, Selection{Mode: Skip}},
		{"VF-16 docs beside a matched file stay quiet", []string{readme, loginForm}, all,
			Selection{Mode: Run, Features: []Feature{login}}},
		{"VF-16 CLAUDE.md is code and selects all", []string{"CLAUDE.md"}, all, Selection{Mode: Run, Features: all}},
		{"VF-16 skill dir only is exempt", []string{".claude/skills/verify-app/SKILL.md", ".claude/skills/verify-app/features/a.md"},
			all, Selection{Mode: Exempt}},
		{"VF-16 skill dir plus code is not exempt", []string{".claude/skills/verify-app/SKILL.md", "web/login/x.ts"},
			all, Selection{Mode: Run, Features: []Feature{login}}},
		{"FV-9 formal skill dir only is exempt", []string{".claude/skills/formal-verify-gate-loop/coverage.md"}, all,
			Selection{Mode: Exempt}},
		{"FV-9 both skill dirs only are exempt", []string{".claude/skills/formal-verify-a/SKILL.md", ".claude/skills/verify-app/features/b.md"},
			all, Selection{Mode: Exempt}},
		{"FV-9 formal skill dir plus code is not exempt", []string{".claude/skills/formal-verify-a/SKILL.md", "web/login/x.ts"},
			all, Selection{Mode: Run, Features: []Feature{login}}},
		{"VF-16 no files is unclear", nil, all, Selection{Mode: Run, Features: all}},
		{"VF-16 no features and code diff runs none", []string{"a.go"}, nil, Selection{Mode: Run}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Select(tc.files, tc.feats)
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("selection (-want +got):\n%s", d)
			}
		})
	}
}

// TestMaintenanceVF17 (see SCENARIOS VF-17): unmapped code and features touched without a map update.
func TestMaintenanceVF17(t *testing.T) {
	login := feat("login", featDir+"/login.md", "web/login/**")
	pay := feat("pay", featDir+"/pay.md", "api/pay/")
	all := []Feature{login, pay}
	tests := []struct {
		name         string
		files        []string
		wantTouched  []Feature
		wantUnmapped []string
	}{
		{"VF-17 touched without update", []string{loginA, "api/pay/b.go"}, all, nil},
		{"VF-17 map file changed too", []string{loginA, featDir + "/login.md"}, nil, nil},
		{"VF-17 any map file counts", []string{"api/pay/b.go", featDir + "/login.md"}, nil, nil},
		{"VF-17 unmapped code listed in order", []string{"x.go", loginA, "y.go"}, []Feature{login},
			[]string{"x.go", "y.go"}},
		{"VF-17 docs are never unmapped", []string{"docs/a.md", readme}, nil, nil},
		{"VF-17 nothing touched", nil, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if d := cmp.Diff(tc.wantTouched, TouchedWithoutUpdate(tc.files, all)); d != "" {
				t.Errorf("touched (-want +got):\n%s", d)
			}
			if d := cmp.Diff(tc.wantUnmapped, Unmapped(tc.files, all)); d != "" {
				t.Errorf("unmapped (-want +got):\n%s", d)
			}
		})
	}
}
