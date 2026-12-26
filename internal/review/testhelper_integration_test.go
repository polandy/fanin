//go:build integration && linux

package review_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/runtime/exec"
)

// see SCENARIOS OC-70: real git answers the package, module and import queries the order needs.
func TestTestHelperRealGitOC70(t *testing.T) {
	const use = "package x\n\nimport _ \"example.com/m/internal/fake\"\n"
	for _, tc := range []struct {
		name        string
		with, after map[string]string
		pass        bool
	}{
		{"OC-70_imported_by_tests_only", map[string]string{"internal/x/y_test.go": use}, nil, true},
		{"OC-70_imported_by_nothing", nil, nil, false},
		{"OC-70_imported_by_its_own_test_only", map[string]string{
			"internal/fake/fake_test.go": "package faketest_test\n\nimport _ \"example.com/m/internal/fake\"\n"}, nil, false},
		{"OC-70_imported_by_production_code", map[string]string{"internal/x/y_test.go": use, "internal/x/y.go": use},
			nil, false},
		{"OC-70_wired_into_production_later", map[string]string{"internal/x/y_test.go": use},
			map[string]string{"internal/x/y.go": use}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			commit := func(files map[string]string) {
				for name, content := range files {
					p := filepath.Join(dir, name)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				realGit(t, dir, "add", "-A")
				realGit(t, dir, "commit", "-q", "-m", "c")
			}
			realGit(t, dir, "init", "-q", "-b", baseBranch)
			commit(map[string]string{"go.mod": "module example.com/m\n"})
			realGit(t, dir, "remote", "add", gitRemote, dir)
			realGit(t, dir, "fetch", "-q", gitRemote)
			realGit(t, dir, "checkout", "-q", "-b", headBranch)
			first := map[string]string{"internal/fake/fake.go": "package faketest\n", "internal/x/z_test.go": "package x\n"}
			maps.Copy(first, tc.with)
			commit(first)
			later := map[string]string{"main.go": "package main\n"}
			maps.Copy(later, tc.after)
			commit(later)
			f := newForge(nil)
			f.pr.HeadSHA = realGit(t, dir, "rev-parse", "HEAD")[:40]
			req := request()
			req.Dir = dir
			_, facts, err := newSetup(exec.Runner{}, f).reviewer().Facts(context.Background(), req)
			if err != nil {
				t.Fatalf("Facts: %v", err)
			}
			if len(facts) != 1 || facts[0].Pass != tc.pass {
				t.Errorf("facts = %+v, want pass %t", facts, tc.pass)
			}
		})
	}
}
