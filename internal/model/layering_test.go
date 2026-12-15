package model_test

import (
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	golangciPath = "../../.golangci.yml"
	statsDir     = "../stats"
)

// storeAllow reads the allow list of the depguard store rule.
func storeAllow(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(golangciPath)
	if err != nil {
		t.Fatalf("read %s: %v", golangciPath, err)
	}
	var cfg struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]struct {
						Allow []string `yaml:"allow"`
					} `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", golangciPath, err)
	}
	rule, ok := cfg.Linters.Settings.Depguard.Rules["store"]
	if !ok {
		t.Fatalf("%s has no depguard rule %q", golangciPath, "store")
	}
	return rule.Allow
}

// TestQL21StoreAllowListStaysStrict: see SCENARIOS QL-21.
func TestQL21StoreAllowListStaysStrict(t *testing.T) {
	want := []string{
		"$gostd",
		"github.com/polandy/fanin/internal/clock",
		"github.com/polandy/fanin/internal/model",
		"modernc.org/sqlite",
	}
	got := slices.Sorted(slices.Values(storeAllow(t)))
	if !slices.Equal(got, want) {
		t.Errorf("store depguard allow = %v, want %v: move the pure function into internal/model", got, want)
	}
}

// TestQL22StatsPackageIsGone: see SCENARIOS QL-22.
func TestQL22StatsPackageIsGone(t *testing.T) {
	if _, err := os.Stat(statsDir); !os.IsNotExist(err) {
		t.Errorf("%s still exists (err %v): derivation code lives in internal/model", statsDir, err)
	}
}

const (
	// scopePkg is both a domain service and a package config must not import.
	scopePkg   = "scope"
	modulePath = "github.com/polandy/fanin/"
	repoRoot   = "../../"
)

// depguardDeny reads the files and deny packages of the depguard rule name.
func depguardDeny(t *testing.T, name string) (files, deny []string) {
	t.Helper()
	raw, err := os.ReadFile(golangciPath)
	if err != nil {
		t.Fatalf("read %s: %v", golangciPath, err)
	}
	var cfg struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]struct {
						Files []string `yaml:"files"`
						Deny  []struct {
							Pkg string `yaml:"pkg"`
						} `yaml:"deny"`
					} `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", golangciPath, err)
	}
	rule, ok := cfg.Linters.Settings.Depguard.Rules[name]
	if !ok {
		t.Fatalf("%s has no depguard rule %q", golangciPath, name)
	}
	for _, d := range rule.Deny {
		deny = append(deny, d.Pkg)
	}
	return rule.Files, deny
}

// TestQL35DomainServicesDenyEdges: see SCENARIOS QL-35.
func TestQL35DomainServicesDenyEdges(t *testing.T) {
	files, deny := depguardDeny(t, "domain-services")
	for _, pkg := range []string{"gate", "review", "owner", "report", "intake", scopePkg} {
		if !slices.Contains(files, "**/internal/"+pkg+"/**") {
			t.Errorf("domain-services files %v lack internal/%s", files, pkg)
		}
	}
	for _, edge := range []string{"api", "notify", "cli", "sched"} {
		if !slices.Contains(deny, modulePath+"internal/"+edge) {
			t.Errorf("domain-services deny %v lacks internal/%s", deny, edge)
		}
	}
}

// TestQL36ConfigDeniesForge: see SCENARIOS QL-36.
func TestQL36ConfigDeniesForge(t *testing.T) {
	_, deny := depguardDeny(t, "config-no-forge")
	for _, pkg := range []string{"forge", scopePkg} {
		if !slices.Contains(deny, modulePath+"internal/"+pkg) {
			t.Errorf("config-no-forge deny %v lacks internal/%s", deny, pkg)
		}
	}
	deps := faninDeps(t, "internal/config")
	for _, d := range deps {
		if d == "internal/forge" || strings.HasPrefix(d, "internal/forge/") {
			t.Errorf("internal/config depends on %s (all fanin deps %v): use internal/pathglob", d, deps)
		}
	}
}

// faninDeps returns the fanin packages dir imports, directly or not, from its non-test files.
func faninDeps(t *testing.T, dir string) []string {
	t.Helper()
	seen := map[string]bool{}
	queue := []string{dir}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, imp := range packageImports(t, cur) {
			rel, ok := strings.CutPrefix(imp, modulePath)
			if !ok || seen[rel] {
				continue
			}
			seen[rel] = true
			queue = append(queue, rel)
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// packageImports lists the imports of the non-test Go files in the repo directory dir.
func packageImports(t *testing.T, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(repoRoot, dir, "*.go"))
	if err != nil {
		t.Fatalf("glob %s: %v", dir, err)
	}
	var out []string
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		for _, imp := range f.Imports {
			out = append(out, strings.Trim(imp.Path.Value, `"`))
		}
	}
	return out
}
