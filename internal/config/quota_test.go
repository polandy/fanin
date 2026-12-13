package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const usageKinds = `kinds:
  claude:
    runtime: herdr
    models: [haiku, sonnet, opus]
    default_model: sonnet
    usage:
      command: [claude-usage, --json]
      five_hour_tokens: 40000000
      weekly_tokens: 400000000
      need_tokens: 3000000
  opencode:
    runtime: herdr
  headless:
    runtime: headless
    models: [haiku, sonnet]
    default_model: haiku
picker:
  kind: headless
  model: haiku
`

const fallbackBlock = "quota_fallback:\n  - {kind: claude, model: sonnet}\n  - {kind: opencode}\n"

// TestQuotaConfigLoads covers SCENARIOS QD-1: a usage block and a fallback list load, with their defaults.
func TestQuotaConfigLoads(t *testing.T) {
	t.Run("QD-1_usage_and_fallback_load_with_defaults", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: usageKinds, fileAlpha: alphaYAML + fallbackBlock}))
		want := &Usage{Command: []string{"claude-usage", "--json"}, FiveHourTokens: 40_000_000,
			WeeklyTokens: 400_000_000, NeedTokens: 3_000_000, WarnPct: DefaultUsageWarnPct,
			Recheck: Duration(DefaultUsageRecheck)}
		if diff := cmp.Diff(want, cfg.WorkerKinds["claude"].Usage); diff != "" {
			t.Errorf("usage (-want +got):\n%s", diff)
		}
		if cfg.WorkerKinds["opencode"].Usage != nil {
			t.Errorf("opencode usage = %+v, want none", cfg.WorkerKinds["opencode"].Usage)
		}
		p, _ := cfg.Project("alpha")
		wantFB := []QuotaCandidate{{Kind: "claude", Model: modelSonnet}, {Kind: "opencode"}}
		if diff := cmp.Diff(wantFB, p.QuotaFallback); diff != "" {
			t.Errorf("quota_fallback (-want +got):\n%s", diff)
		}
		if DefaultUsageRecheck != 10*time.Minute || DefaultUsageWarnPct != 80 {
			t.Errorf("defaults = %v, %d; want 10m and 80", DefaultUsageRecheck, DefaultUsageWarnPct)
		}
	})
}

// TestQuotaConfigRefused covers SCENARIOS QD-1: a bad usage block or fallback list fails the load naming the key.
func TestQuotaConfigRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds string
		extra string
		file  string
		ptr   string
	}{
		{"QD-1_unknown_usage_key", strings.Replace(usageKinds, "need_tokens: 3000000", "need_tokens: 3000000\n      bogus: 1", 1),
			"", fileWorkerKinds, "/kinds/claude/usage"},
		{"QD-1_empty_command", strings.Replace(usageKinds, "[claude-usage, --json]", "[]", 1), "", fileWorkerKinds,
			"/kinds/claude/usage/command"},
		{"QD-1_missing_capacity", strings.Replace(usageKinds, "      weekly_tokens: 400000000\n", "", 1), "",
			fileWorkerKinds, "/kinds/claude/usage"},
		{"QD-1_warn_pct_out_of_range", strings.Replace(usageKinds, "need_tokens: 3000000", "need_tokens: 3000000\n      warn_pct: 101", 1),
			"", fileWorkerKinds, "/kinds/claude/usage/warn_pct"},
		{"QD-1_unknown_fallback_kind", usageKinds, "quota_fallback:\n  - {kind: nope}\n", fileAlpha,
			"/quota_fallback/0/kind"},
		{"QD-1_fallback_model_not_of_kind", usageKinds, "quota_fallback:\n  - {kind: claude, model: gpt}\n", fileAlpha,
			"/quota_fallback/0/model"},
		{"QD-1_fallback_model_on_a_kind_without_models", usageKinds, "quota_fallback:\n  - {kind: opencode, model: sonnet}\n",
			fileAlpha, "/quota_fallback/0/model"},
		{"QD-1_duplicate_candidate", usageKinds, "quota_fallback:\n  - {kind: claude, model: haiku}\n  - {kind: claude, model: haiku}\n",
			fileAlpha, "/quota_fallback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: tc.kinds, fileAlpha: alphaYAML + tc.extra})))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.ptr) || !strings.Contains(err.Error(), tc.file) {
				t.Errorf("Load = %v, want ErrInvalid naming %s in %s", err, tc.ptr, tc.file)
			}
		})
	}
}
