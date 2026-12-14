package model_test

import (
	"os"
	"slices"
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
