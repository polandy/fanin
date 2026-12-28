package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// Strings the error tests look for.
const (
	unknownKey     = "colour"
	keyMaxParallel = "max_parallel"
	wordRetired    = "retired"
	fileAlpha      = "projects/alpha.yaml"
	fileBeta       = "projects/beta.yaml"
	ptrDefaults    = "/defaults"
)

const (
	faninYAML = `listen: 127.0.0.1:7420
store: data/fanin.db
log:
  format: text
owner_token_env: FANIN_OWNER_TOKEN
defaults:
  review_skill: /team-review
  budgets:
    fix_rounds_per_run: 4
`
	hostsYAML = `hosts:
  host-a:
    address: host-a.example.com
`
	forgesYAML = `forges:
  github:
    kind: github
    token_env: GH_TOKEN
  gitea:
    kind: gitea
    url: https://git.example.com
    token_env: GITEA_TOKEN
`
	kindsYAML = `kinds:
  claude:
    runtime: herdr
    models: [haiku, sonnet, opus]
    default_model: sonnet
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
	alphaYAML = `path: /path/to/alpha
host: local
forge: github
base: trunk
fallback: opencode
max_parallel: 2
budgets:
  fix_rounds_per_run: 1
`
	betaYAML = `path: /path/to/beta
host: host-a
forge: gitea
worker_kind: opencode
max_parallel: 1
model: sonnet
`
)

func baseTree() map[string]string {
	return map[string]string{
		fileFanin: faninYAML, fileHosts: hostsYAML, fileForges: forgesYAML, fileWorkerKinds: kindsYAML,
		fileTriggers: "", fileAlpha: alphaYAML, fileBeta: betaYAML,
	}
}

// writeTree writes files (relative path to body) into a fresh config directory.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// with returns the base tree with edits applied.
func with(edits map[string]string) map[string]string {
	files := baseTree()
	for k, v := range edits {
		files[k] = v
	}
	return files
}

func mustLoad(t *testing.T, files map[string]string) (Config, string) {
	t.Helper()
	dir := writeTree(t, files)
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg, dir
}

// TestLoad covers SCENARIOS ST-4: the project file gives path, host, forge, base and fallback; local is this host;
// a project value wins over the daemon default, which wins over the schema default.
func TestLoad(t *testing.T) {
	cfg, dir := mustLoad(t, baseTree())
	if cfg.Listen != "127.0.0.1:7420" || cfg.Store != filepath.Join(dir, "data", "fanin.db") ||
		cfg.Log != (Log{Format: LogText, Level: LevelInfo}) || cfg.OwnerTokenEnv != "FANIN_OWNER_TOKEN" {
		t.Errorf("daemon keys = %+v", cfg)
	}
	alpha, ok := cfg.Project("alpha")
	if !ok {
		t.Fatal("project alpha missing")
	}
	beta, _ := cfg.Project("beta")
	t.Run("ST-4_project_registry_keys", func(t *testing.T) {
		got := [...]string{alpha.Path, alpha.Host, alpha.Forge, alpha.Base, alpha.Fallback}
		want := [...]string{"/path/to/alpha", HostLocal, "github", "trunk", "opencode"}
		if got != want {
			t.Errorf("alpha = %v, want %v", got, want)
		}
	})
	t.Run("SP-12_worktree_dir_is_optional", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"worktree_dir: /work/trees\n"}))
		if got, _ := cfg.Project("alpha"); got.WorktreeDir != "/work/trees" || beta.WorktreeDir != "" {
			t.Errorf("worktree_dir = %q and %q, want /work/trees and none", got.WorktreeDir, beta.WorktreeDir)
		}
	})
	t.Run("RP-26_hook_retry_defaults_to_true_and_a_project_opts_out", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "hook:\n  retry: false\n"}))
		if got, _ := cfg.Project("alpha"); got.Hook.Retry || !beta.Hook.Retry {
			t.Errorf("hook.retry = %v and beta %v, want false and the default true", got.Hook.Retry, beta.Hook.Retry)
		}
	})
	t.Run("GH-48_gate_review_parallel_defaults_to_true_and_a_project_opts_out", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  review_parallel: false\n"}))
		if got, _ := cfg.Project("alpha"); got.Gate.ReviewParallel || !beta.Gate.ReviewParallel {
			t.Errorf("gate.review_parallel = %v and beta %v, want false and the default true", got.Gate.ReviewParallel,
				beta.Gate.ReviewParallel)
		}
	})
	t.Run("AW-17_verify_steps_and_timeout", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
			"verify:\n  - name: lint\n    run: make lint\n  - name: test\n    run: make test\n    heavy: true\n"}))
		got, _ := cfg.Project("alpha")
		want := []VerifyStep{{Name: "lint", Run: "make lint"}, {Name: "test", Run: "make test", Heavy: true}}
		if diff := cmp.Diff(want, got.Verify); diff != "" {
			t.Errorf("verify (-want +got):\n%s", diff)
		}
		if got.VerifyTimeout != Duration(15*time.Minute) || beta.Verify != nil {
			t.Errorf("verify_timeout %s and beta verify %v, want 15m and none", time.Duration(got.VerifyTimeout),
				beta.Verify)
		}
	})
	t.Run("AW-17_verify_step_needs_a_command", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "verify:\n  - name: lint\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid for a verify step without run", err)
		}
	})
	t.Run("AW-38_max_tokens_per_run_follows_the_daemon_default_and_the_project", func(t *testing.T) {
		yamls := map[string]string{
			fileFanin: strings.Replace(faninYAML, "    fix_rounds_per_run: 4\n",
				"    fix_rounds_per_run: 4\n    max_tokens_per_run: 40000000\n", 1),
			fileAlpha: strings.Replace(alphaYAML, "budgets:\n", "budgets:\n  max_tokens_per_run: 7000000\n", 1),
		}
		cfg, _ := mustLoad(t, with(yamls))
		got, _ := cfg.Project("alpha")
		other, _ := cfg.Project("beta")
		if got.Budgets.MaxTokensPerRun != 7_000_000 || other.Budgets.MaxTokensPerRun != 40_000_000 {
			t.Errorf("max_tokens_per_run = %d for alpha and %d for beta, want 7000000 and 40000000",
				got.Budgets.MaxTokensPerRun, other.Budgets.MaxTokensPerRun)
		}
	})
	t.Run("ST-4_local_is_this_host", func(t *testing.T) {
		if h := cfg.HostOf(alpha); !h.Local || h.Name != HostLocal {
			t.Errorf("HostOf(alpha) = %+v, want this host", h)
		}
		if h := cfg.HostOf(beta); h.Local || h.Address != "host-a.example.com" {
			t.Errorf("HostOf(beta) = %+v, want host-a", h)
		}
	})
	t.Run("ST-4_project_value_overrides_daemon_default", func(t *testing.T) {
		if alpha.Budgets.FixRoundsPerRun != 1 {
			t.Errorf("fix_rounds_per_run = %d, want the project's 1", alpha.Budgets.FixRoundsPerRun)
		}
		if alpha.ReviewSkill != "/team-review" {
			t.Errorf("review_skill = %q, want the daemon default", alpha.ReviewSkill)
		}
		if beta.Budgets.FixRoundsPerRun != 4 {
			t.Errorf("beta fix_rounds_per_run = %d, want the daemon default 4", beta.Budgets.FixRoundsPerRun)
		}
	})
	t.Run("GD-9_stop_requires_base_defaults_to_overlap", func(t *testing.T) {
		if beta.StopRequiresBase != StopRequiresBaseOverlap {
			t.Errorf("beta stop_requires_base = %q, want %q", beta.StopRequiresBase, StopRequiresBaseOverlap)
		}
	})
	t.Run("ST-4_schema_defaults_fill_the_rest", func(t *testing.T) {
		want := Budgets{FixRoundsPerRun: 4, RolloverPct: 75, MaxTokensPerRun: 3000000, MaxRunsPerTask: 3, ColdHandoverTokens: 60000,
			State: StateBudgets{Reported: Duration(2 * time.Minute), GateRead: Duration(2 * time.Minute),
				ReviewStart: Duration(10 * time.Minute), CIPending: Duration(2 * time.Hour), CIBacklog: Duration(8 * time.Hour),
				QueuedBlocked: Duration(24 * time.Hour), OwnerReminder: Duration(24 * time.Hour)}}
		if diff := cmp.Diff(want, beta.Budgets); diff != "" {
			t.Errorf("budgets (-want +got):\n%s", diff)
		}
		if beta.Base != "main" || beta.OCMerge != OCMergeAuto || beta.Loop != LoopBash || beta.StallAfter != Duration(15*time.Minute) ||
			beta.WorkerTimeout != Duration(45*time.Minute) || beta.WorkerMaxWall != Duration(90*time.Minute) ||
			beta.ReviewSkill != "/team-review" || beta.PostMergeFail != PostMergeFailHoldMerges ||
			beta.PostMergeHookTimeout != Duration(30*time.Minute) {
			t.Errorf("beta defaults = %+v", beta)
		}
		gh := GitHubGate{WatchTimeout: Duration(30 * time.Minute), Settle: Duration(20 * time.Second), AdvisoryWait: Duration(20 * time.Minute), RequiredWait: Duration(15 * time.Minute), MaxWaits: 12,
			StatusURL: "https://www.githubstatus.com/api/v2/components.json", StatusComponent: "Actions",
			StatusInterval: Duration(5 * time.Minute), CancelRejectedCI: true}
		gt := GiteaGate{PollInterval: Duration(time.Minute), NociAfterPolls: 5, MaxPolls: 40}
		if diff := cmp.Diff(Gate{GitHub: gh, Gitea: gt, ReviewParallel: true, NetworkOutage: Duration(2 * time.Hour), RateLimitResets: 3}, beta.Gate); diff != "" {
			t.Errorf("gate (-want +got):\n%s", diff)
		}
		if beta.ReviewKind != ReviewKindClaude {
			t.Errorf("beta review_kind %q, want %s (OC-11)", beta.ReviewKind, ReviewKindClaude)
		}
		if beta.Arbiter != "recommend" || beta.ArbiterModel != modelOpus {
			t.Errorf("beta arbiter %q model %q, want the defaults recommend and opus (OC-31)", beta.Arbiter, beta.ArbiterModel)
		}
		if beta.ReviewModel != "sonnet" || beta.ReviewTimeout != Duration(30*time.Minute) {
			t.Errorf("beta review_model %q review_timeout %s, want sonnet and 30m (OC-3)", beta.ReviewModel,
				time.Duration(beta.ReviewTimeout))
		}
	})
	t.Run("ST-1_projects_in_name_order", func(t *testing.T) {
		if names := cfg.ProjectNames(); !cmp.Equal(names, []string{projAlpha, "beta"}) {
			t.Errorf("ProjectNames = %v", names)
		}
	})
}

// TestLoadMergePolicyMG12 covers SCENARIOS MG-12: merge.policy defaults to auto, a project sets go and auto_paths.
func TestLoadMergePolicyMG12(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "merge:\n  policy: go\n" +
		"  auto_paths: [docs/, \"**/*.md\"]\n"}))
	alpha, _ := cfg.Project(projAlpha)
	beta, _ := cfg.Project("beta")
	want := Merge{LockWait: Duration(time.Hour), LockLease: Duration(10 * time.Minute), Policy: MergePolicyGo,
		RetryAttempts: 3, ConflictRuns: 2, MovedRounds: 3, AutoPaths: []string{"docs/", "**/*.md"}, ReleaseFreeze: ReleaseFreezeOff}
	if diff := cmp.Diff(want, alpha.Merge); diff != "" {
		t.Errorf("alpha merge (-want +got):\n%s", diff)
	}
	if beta.Merge.Policy != MergePolicyAuto || len(beta.Merge.AutoPaths) != 0 {
		t.Errorf("beta merge = %+v, want policy %s without auto_paths", beta.Merge, MergePolicyAuto)
	}
}

// TestLoadReleaseFreezeMG31 covers SCENARIOS MG-31: merge.release_freeze defaults to off, a project sets auto.
func TestLoadReleaseFreezeMG31(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "merge:\n  release_freeze: auto\n"}))
	alpha, _ := cfg.Project(projAlpha)
	beta, _ := cfg.Project("beta")
	if alpha.Merge.ReleaseFreeze != ReleaseFreezeAuto || beta.Merge.ReleaseFreeze != ReleaseFreezeOff {
		t.Errorf("release_freeze alpha %q beta %q, want %q and %q", alpha.Merge.ReleaseFreeze,
			beta.Merge.ReleaseFreeze, ReleaseFreezeAuto, ReleaseFreezeOff)
	}
}

// TestLoadMergeTrailersMG6 covers SCENARIOS MG-6: merge.trailers end every squash body of the project.
func TestLoadMergeTrailersMG6(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "merge:\n  trailers: [\"Merged-By: fanind\"]\n"}))
	alpha, _ := cfg.Project(projAlpha)
	if diff := cmp.Diff([]string{"Merged-By: fanind"}, alpha.Merge.Trailers); diff != "" {
		t.Errorf("alpha trailers (-want +got):\n%s", diff)
	}
}

func TestLoadReviewChecksOC10(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "review_checks:\n  - kind: render\n" +
		"  - kind: render\n    artifact: shots\n    widths: [800]\n    max_files: 3\n    max_bytes: 1000\n"}))
	want := []ReviewCheck{
		{Kind: ReviewCheckRender, Artifact: "fanin-render", Widths: []int{1280, 390}, MaxFiles: 20, MaxBytes: 20971520},
		{Kind: ReviewCheckRender, Artifact: "shots", Widths: []int{800}, MaxFiles: 3, MaxBytes: 1000},
	}
	alpha, beta := cfg.Projects[0], cfg.Projects[1]
	if diff := cmp.Diff(want, alpha.ReviewChecks); diff != "" {
		t.Errorf("review_checks (-want +got):\n%s", diff)
	}
	if len(beta.ReviewChecks) != 0 {
		t.Errorf("beta review_checks = %+v, want none", beta.ReviewChecks)
	}
}

func TestLoadReviewScreenshotHostsOC51(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML +
		"review_screenshot_hosts: [img.example, github.com/user-attachments/]\n"}))
	alpha, beta := cfg.Projects[0], cfg.Projects[1]
	if diff := cmp.Diff([]string{"img.example", "github.com/user-attachments/"}, alpha.ReviewScreenshotHosts); diff != "" {
		t.Errorf("review_screenshot_hosts (-want +got):\n%s", diff)
	}
	if len(beta.ReviewScreenshotHosts) != 0 {
		t.Errorf("beta review_screenshot_hosts = %v, want none (the review's default)", beta.ReviewScreenshotHosts)
	}
}

func TestLoadOptionalFilesMayBeMissing(t *testing.T) {
	cfg, _ := mustLoad(t, map[string]string{fileFanin: faninYAML})
	if len(cfg.Projects) != 0 || cfg.Log.Level != LevelInfo {
		t.Errorf("cfg = %+v, want no projects and defaults", cfg)
	}
}

// TestLoadRefusesABadConfig covers SCENARIOS ST-4 and LN-2: a bad config refuses to start and names the file,
// the path and the rule.
func TestLoadRefusesABadConfig(t *testing.T) {
	alpha := fileAlpha
	for _, tc := range []struct {
		name  string
		edits map[string]string
		file  string
		want  []string
	}{
		{"ST-4_unknown_host", map[string]string{alpha: strings.Replace(alphaYAML, "host: local", "host: nowhere", 1)},
			alpha, []string{"/host", `"nowhere"`, ruleHostKnown}},
		{"ST-4_unknown_forge", map[string]string{alpha: strings.Replace(alphaYAML, "forge: github", "forge: none", 1)},
			alpha, []string{"/forge", `"none"`, ruleForgeKnown}},
		{"ST-4_unknown_fallback_kind", map[string]string{alpha: strings.Replace(alphaYAML, "opencode", "nope", 1)},
			alpha, []string{"/fallback", `"nope"`, ruleKindKnown}},
		{"ST-4_model_the_kind_does_not_take", map[string]string{alpha: alphaYAML + "model: gpt\n"},
			alpha, []string{"/model", `"gpt"`, ruleModelKnown}},
		{"ST-4_picker_model_unknown", map[string]string{fileWorkerKinds: strings.Replace(kindsYAML, "  model: haiku",
			"  model: opus", 1)}, fileWorkerKinds, []string{"/picker/model", `"opus"`, ruleModelKnown}},
		{"ST-4_unknown_key", map[string]string{alpha: alphaYAML + "colour: blue\n"}, alpha, []string{unknownKey}},
		{"ST-4_unknown_nested_key", map[string]string{fileFanin: strings.Replace(faninYAML, "format: text",
			"format: text\n  colour: blue", 1)}, fileFanin, []string{"/log", unknownKey}},
		{"ST-4_unknown_defaults_key", map[string]string{fileFanin: faninYAML + "  colour: blue\n"}, fileFanin,
			[]string{ptrDefaults, unknownKey}},
		{"ST-4_unknown_file", map[string]string{"extra.yaml": "a: 1\n"}, "extra.yaml", []string{fileFanin}},
		{"ST-4_project_yml_is_not_skipped", map[string]string{"projects/gamma.yml": alphaYAML}, "gamma.yml",
			[]string{ruleFileKnown, extYAML}},
		{"ST-4_gitea_without_url", map[string]string{fileForges: strings.Replace(forgesYAML,
			"    url: https://git.example.com\n", "", 1)}, fileForges, []string{"/forges/gitea", "url"}},
		{"ST-4_secret_value_instead_of_name", map[string]string{fileForges: strings.Replace(forgesYAML, "GH_TOKEN",
			"ghp_abc123", 1)}, fileForges, []string{"/forges/github/token_env"}},
		{"ST-4_local_in_hosts", map[string]string{fileHosts: hostsYAML + "  local:\n    address: x\n"}, fileHosts,
			[]string{"/hosts"}},
		{"ST-6_project_pinned_to_observe_host", map[string]string{fileHosts: hostsYAML + "    observe: true\n",
			alpha: strings.Replace(alphaYAML, "host: local", "host: host-a", 1)}, alpha,
			[]string{"/host", `"host-a"`, ruleHostObserve}},
		{"ST-4_relative_path", map[string]string{alpha: strings.Replace(alphaYAML, "/path/to/alpha", "alpha", 1)},
			alpha, []string{"/path"}},
		{"SP-12_relative_worktree_dir", map[string]string{alpha: alphaYAML + "worktree_dir: trees\n"}, alpha,
			[]string{"/worktree_dir"}},
		{"OC-10_unknown_review_check_kind", map[string]string{alpha: alphaYAML + "review_checks:\n  - kind: lint\n"},
			alpha, []string{"/review_checks/0/kind"}},
		{"OC-10_render_width_zero", map[string]string{alpha: alphaYAML + "review_checks:\n  - kind: render\n" +
			"    widths: [0]\n"}, alpha, []string{"/review_checks/0/widths/0"}},
		{"OC-10_render_unknown_key", map[string]string{alpha: alphaYAML + "review_checks:\n  - kind: render\n" +
			"    colour: blue\n"}, alpha, []string{"/review_checks/0"}},
		{"OC-51_screenshot_host_with_a_scheme", map[string]string{alpha: alphaYAML +
			"review_screenshot_hosts: [\"https://img.example\"]\n"}, alpha, []string{"/review_screenshot_hosts/0"}},
		{"OC-10_review_checks_not_a_default", map[string]string{fileFanin: faninYAML + "  review_checks: []\n"},
			fileFanin, []string{ptrDefaults}},
		{"ST-4_bad_duration", map[string]string{alpha: alphaYAML + "stall_after: soon\n"}, alpha,
			[]string{"/stall_after", "soon"}},
		{"ST-4_bad_project_file_name", map[string]string{"projects/Alpha Two.yaml": alphaYAML}, "Alpha Two.yaml",
			[]string{"name"}},
		{"ST-4_not_yaml", map[string]string{fileFanin: "listen: ["}, fileFanin, []string{"yaml"}},
		{"ST-4_missing_store", map[string]string{fileFanin: strings.Replace(faninYAML, "store: data/fanin.db\n", "",
			1)}, fileFanin, []string{"store"}},
		{"OC-11_unknown_review_kind", map[string]string{alpha: alphaYAML + "review_kind: codex\n"}, alpha,
			[]string{"/review_kind"}},
		{"OC-31_unknown_arbiter_authority", map[string]string{alpha: alphaYAML + "arbiter: always\n"}, alpha,
			[]string{"/arbiter"}},
		{"GD-9_unknown_stop_requires_base", map[string]string{alpha: alphaYAML + "stop_requires_base: never\n"}, alpha,
			[]string{"/stop_requires_base"}},
		{"MG-9_unknown_post_merge_fail", map[string]string{alpha: alphaYAML + "post_merge_fail: retry\n"}, alpha,
			[]string{"/post_merge_fail"}},
		{"MG-10_bad_post_merge_hook_timeout", map[string]string{alpha: alphaYAML + "post_merge_hook_timeout: soon\n"},
			alpha, []string{"/post_merge_hook_timeout"}},
		{"GT-13_pre_go_host_without_check", map[string]string{alpha: alphaYAML + "pre_go_check_host: nixos-box\n"}, alpha,
			[]string{"/pre_go_check_host", rulePreGoHost}},
		{"GT-13_pre_go_timeout_without_check", map[string]string{alpha: alphaYAML + "pre_go_check_timeout: 5m\n"}, alpha,
			[]string{"/pre_go_check_timeout", rulePreGoHost}},
		{"GT-13_bad_pre_go_timeout", map[string]string{alpha: alphaYAML + "pre_go_check: x\npre_go_check_timeout: soon\n"},
			alpha, []string{"/pre_go_check_timeout"}},
		{"RP-26_hook_retry_not_a_bool", map[string]string{alpha: alphaYAML + "hook:\n  retry: maybe\n"}, alpha,
			[]string{"/hook/retry"}},
		{"MG-12_unknown_merge_policy", map[string]string{alpha: alphaYAML + "merge:\n  policy: later\n"}, alpha,
			[]string{"/merge/policy"}},
		{"MG-12_auto_path_outside_the_repo", map[string]string{alpha: alphaYAML + "merge:\n  auto_paths: [../x]\n"},
			alpha, []string{"/merge/auto_paths/0", `"../x"`, ruleGlob}},
		{"MG-13_release_branch_bad_glob", map[string]string{alpha: alphaYAML + "merge:\n  release_branches: [\"rel/[\"]\n"},
			alpha, []string{"/merge/release_branches/0", ruleGlob}},
		{"MG-31_unknown_release_freeze", map[string]string{alpha: alphaYAML + "merge:\n  release_freeze: always\n"},
			alpha, []string{"/merge/release_freeze"}},
		{"MG-12_auto_path_bad_glob", map[string]string{alpha: alphaYAML + "merge:\n  auto_paths: [\"docs/[\"]\n"},
			alpha, []string{"/merge/auto_paths/0", ruleGlob}},
		{"MG-6_merge_trailer_without_a_key", map[string]string{alpha: alphaYAML + "merge:\n  trailers: [\"no colon\"]\n"},
			alpha, []string{"/merge/trailers/0"}},
		{"MG-6_merge_trailer_key_with_a_space", map[string]string{alpha: alphaYAML + "merge:\n  trailers: [\"A B: x\"]\n"},
			alpha, []string{"/merge/trailers/0"}},
		// max_parallel replaces lanes (see SCENARIOS LN-2).
		{"LN-2_max_parallel_zero", map[string]string{alpha: strings.Replace(alphaYAML, "max_parallel: 2",
			"max_parallel: 0", 1)}, alpha, []string{ptrMaxParallel, "minimum"}},
		{"LN-2_max_parallel_missing", map[string]string{alpha: strings.Replace(alphaYAML, "max_parallel: 2\n", "",
			1)}, alpha, []string{keyMaxParallel, "required"}},
		{"LN-2_max_parallel_not_a_default", map[string]string{fileFanin: faninYAML + "  max_parallel: 3\n"},
			fileFanin, []string{ptrDefaults, keyMaxParallel}},
		{"LN-2_retired_lanes", map[string]string{alpha: alphaYAML + "lanes: [a, b]\n"}, alpha,
			[]string{"/lanes", wordRetired, keyMaxParallel}},
		{"ST-4_retired_machine", map[string]string{alpha: alphaYAML + "machine: host-a\n"}, alpha,
			[]string{"/machine", wordRetired, "host"}},
		{"ST-4_retired_default", map[string]string{fileFanin: faninYAML + "  lanes: [a]\n"}, fileFanin,
			[]string{"/defaults/lanes", wordRetired, keyMaxParallel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, with(tc.edits))
			_, err := Load(dir)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load: %v, want ErrInvalid", err)
			}
			for _, s := range append([]string{tc.file}, tc.want...) {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not name %q", err, s)
				}
			}
		})
	}
}

func TestLoadUnreadableIsErrRead(t *testing.T) {
	for name, dir := range map[string]func(t *testing.T) string{
		"missing dir":   func(t *testing.T) string { return filepath.Join(t.TempDir(), "none") },
		"missing fanin": func(t *testing.T) string { return writeTree(t, map[string]string{fileHosts: hostsYAML}) },
		"a file": func(t *testing.T) string {
			return filepath.Join(writeTree(t, map[string]string{fileFanin: faninYAML}), fileFanin)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(dir(t)); !errors.Is(err, ErrRead) {
				t.Fatalf("Load: %v, want ErrRead", err)
			}
		})
	}
}

func TestLoadRelativeDirGivesAnAbsoluteStore(t *testing.T) {
	dir := writeTree(t, map[string]string{fileFanin: faninYAML})
	t.Chdir(filepath.Dir(dir))
	got, err := Load(filepath.Base(dir))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join(dir, "data", "fanin.db"); got.Store != want {
		t.Errorf("Store = %q, want %q", got.Store, want)
	}
}

func TestExamplesLoad(t *testing.T) {
	if _, err := Load(filepath.Join("..", "..", "config", "examples")); err != nil {
		t.Fatalf("config/examples: %v", err)
	}
}

func TestLoadSchemasIndependentOfCwd(t *testing.T) {
	dir := writeTree(t, map[string]string{fileFanin: faninYAML})
	t.Chdir(t.TempDir())
	if _, err := Load(dir); err != nil {
		t.Fatalf("Load from a directory without schemas: %v", err)
	}
	t.Chdir(t.TempDir())
	if err := validateDoc(schemaProject, map[string]any{}); err != nil && strings.Contains(err.Error(), "embedded schema") {
		t.Fatalf("validateDoc after a cwd change: %v", err)
	}
}

// TestLoadRedaction covers SCENARIOS FG-1: the redaction key loads, and a pattern that does not compile is a config
// error naming it.
func TestLoadRedaction(t *testing.T) {
	good := faninYAML + "redaction:\n  hosts: [ci.example.com]\n  patterns:\n    - {match: 'ticket-(\\d+)', replace: 'T-$1'}\n"
	cfg, _ := mustLoad(t, with(map[string]string{fileFanin: good}))
	want := Redaction{Hosts: []string{"ci.example.com"}, Patterns: []RedactionPattern{{Match: `ticket-(\d+)`, Replace: "T-$1"}}}
	if diff := cmp.Diff(want, cfg.Redaction); diff != "" {
		t.Errorf("Redaction (-want +got):\n%s", diff)
	}
	bad := faninYAML + "redaction:\n  patterns:\n    - {match: '(', replace: x}\n"
	_, err := Load(writeTree(t, with(map[string]string{fileFanin: bad})))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Load = %v, want ErrInvalid", err)
	}
	for _, s := range []string{fileFanin, "/redaction/patterns/0/match", ruleRegexp} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not name %q", err, s)
		}
	}
	unknown := faninYAML + "redaction:\n  colour: blue\n"
	if _, err := Load(writeTree(t, with(map[string]string{fileFanin: unknown}))); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown redaction key: Load = %v, want ErrInvalid", err)
	}
}

// TestRequiredChecks covers SCENARIOS GH-22: a project lists the check names its PR head must post; an empty name
// is refused.
func TestRequiredChecks(t *testing.T) {
	t.Run("GH-22_the_project_lists_required_checks", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  required_checks: [ci, deploy]\n"}))
		alpha, _ := cfg.Project("alpha")
		if diff := cmp.Diff([]string{"ci", "deploy"}, alpha.Gate.RequiredChecks); diff != "" {
			t.Errorf("required_checks (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-22_an_empty_name_is_an_error", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  required_checks: [\"\"]\n"}))
		if _, err := Load(dir); err == nil {
			t.Fatal("Load = nil error, want the empty required check refused")
		}
	})
}

// TestOwnerPathsFile covers SCENARIOS QL-16: a project names its repo's owner-path list; an absolute path or one
// leaving the repo is refused.
func TestOwnerPathsFile(t *testing.T) {
	t.Run("QL-16_the_project_names_the_list", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  owner_paths_file: .fanin/owner-paths\n"}))
		alpha, _ := cfg.Project("alpha")
		beta, _ := cfg.Project("beta")
		if alpha.Gate.OwnerPathsFile != ".fanin/owner-paths" || beta.Gate.OwnerPathsFile != "" {
			t.Errorf("owner_paths_file = %q and %q, want .fanin/owner-paths and none", alpha.Gate.OwnerPathsFile,
				beta.Gate.OwnerPathsFile)
		}
	})
	for _, bad := range []string{"/etc/owner-paths", "../owner-paths", "a/../../b", "\"\""} {
		t.Run("QL-16_refuses_"+bad, func(t *testing.T) {
			dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "gate:\n  owner_paths_file: " + bad + "\n"}))
			if _, err := Load(dir); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestLoadObserveHost covers SCENARIOS ST-6: an observe-only host loads and is flagged; a project may not use it.
func TestLoadObserveHost(t *testing.T) {
	t.Run("ST-6_observe_host_loads_flagged", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileHosts: hostsYAML + "  orch:\n    address: orch.example.com\n    observe: true\n"}))
		if h := cfg.Hosts["orch"]; !h.Observe || h.Address != "orch.example.com" {
			t.Errorf("orch = %+v, want observe with its address", h)
		}
		cfg, _ = mustLoad(t, baseTree())
		if cfg.Hosts["host-a"].Observe {
			t.Errorf("host-a observes without the key")
		}
	})
}

// TestLoadRemoteLoopFaninCR16 covers SCENARIOS CR-16: loop: fanin on a remote host without its host keys is a config error.
func TestLoadRemoteLoopFaninCR16(t *testing.T) {
	t.Run("CR-16_bare_remote_host_with_loop_fanin_is_refused_naming_project_and_key", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileBeta: betaYAML + "loop: fanin\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load error = %v, want ErrInvalid", err)
		}
		for _, want := range []string{"beta", "/host", "host-a", ruleRemoteHostKeys} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
	})
	t.Run("CR-16_local_host_with_loop_fanin_passes", func(t *testing.T) {
		mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "loop: fanin\n"}))
	})
	t.Run("CR-16_remote_host_with_loop_bash_passes", func(t *testing.T) {
		mustLoad(t, with(map[string]string{fileBeta: betaYAML + "loop: bash\n"}))
	})
}

// see SCENARIOS DP-30: self_deploy.min_interval is read, defaults to 0 and a negative value is refused.
func TestDP30MinInterval(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  min_interval: 2h\n"}))
	if got := cfg.SelfDeploy.MinInterval.Std(); got != 2*time.Hour {
		t.Errorf("MinInterval = %v, want 2h", got)
	}
	cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  min_interval: 0s\n"}))
	if got := cfg.SelfDeploy.MinInterval.Std(); got != 0 {
		t.Errorf("MinInterval = %v, want 0", got)
	}
	cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  min_interval: 0\n"}))
	if got := cfg.SelfDeploy.MinInterval.Std(); got != 0 {
		t.Errorf("unquoted MinInterval = %v, want 0", got)
	}
	_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  min_interval: -1m\n"})))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "/self_deploy/min_interval") {
		t.Errorf("Load = %v, want ErrInvalid naming /self_deploy/min_interval", err)
	}
}

// see SCENARIOS RP-59: self_deploy.verify_hold_max bounds the verify hold; it defaults to 5m, also without
// self_deploy, and a value that is no duration above zero is refused.
func TestRP59VerifyHoldMax(t *testing.T) {
	cfg, _ := mustLoad(t, baseTree())
	if got := cfg.VerifyHoldMax(); got != 5*time.Minute {
		t.Errorf("VerifyHoldMax without self_deploy = %v, want 5m", got)
	}
	cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML}))
	if got := cfg.VerifyHoldMax(); got != DefaultVerifyHoldMax {
		t.Errorf("VerifyHoldMax unset = %v, want the default", got)
	}
	cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML + "  verify_hold_max: 90s\n"}))
	if got := cfg.VerifyHoldMax(); got != 90*time.Second {
		t.Errorf("VerifyHoldMax = %v, want 90s", got)
	}
	for _, bad := range []string{"0s", "-1m", "5 minutes"} {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + selfDeployYAML +
			"  verify_hold_max: " + bad + "\n"})))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "verify_hold_max") {
			t.Errorf("Load with verify_hold_max %s = %v, want ErrInvalid naming verify_hold_max", bad, err)
		}
	}
}
