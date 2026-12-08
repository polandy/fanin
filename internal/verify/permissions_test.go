package verify_test

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
)

// cliSeparators split a compound command the way claude's Bash rule check does (permissions docs, "Compound
// commands"); "|" comes after "||" and "|&" so those stay whole.
var cliSeparators = regexp.MustCompile(`&&|\|\||\|&|;|\||&|\n`)

// cliAssignment is a leading VAR=value: an allow rule never matches past one, a deny rule always does.
var cliAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*\s+`)

// cliAllows is a faithful fake of claude's Bash permission check for unquoted commands without redirects, per
// https://code.claude.com/docs/en/permissions: every subcommand must be allowed; a deny rule refuses a subcommand
// it matches, even past an assignment; "cd" into the working directory is read-only and needs no rule; "X:*" at the
// end matches X alone or X and arguments; any other "*" matches any text, spaces and "/" included.
func cliAllows(command, wt string, allow, deny []string) bool {
	for _, sub := range cliSeparators.Split(command, -1) {
		sub = strings.TrimSpace(sub)
		if sub == "" {
			continue
		}
		bare := sub
		for cliAssignment.MatchString(bare) {
			bare = cliAssignment.ReplaceAllString(bare, "")
		}
		if cliMatchesAny(bare, deny) {
			return false
		}
		if dir, ok := strings.CutPrefix(sub, "cd "); ok {
			dir = filepath.Clean(strings.TrimSpace(dir))
			if dir == wt || strings.HasPrefix(dir, wt+"/") {
				continue
			}
		}
		if !cliMatchesAny(sub, allow) {
			return false
		}
	}
	return true
}

func cliMatchesAny(sub string, rules []string) bool {
	for _, rule := range rules {
		pat, ok := strings.CutPrefix(rule, "Bash(")
		if !ok {
			continue
		}
		pat = strings.TrimSuffix(pat, ")")
		if prefix, ok := strings.CutSuffix(pat, ":*"); ok {
			if sub == prefix || strings.HasPrefix(sub, prefix+" ") {
				return true
			}
			continue
		}
		parts := strings.Split(pat, "*")
		for i, p := range parts {
			parts[i] = regexp.QuoteMeta(p)
		}
		if regexp.MustCompile(`^` + strings.Join(parts, `.*`) + `$`).MatchString(sub) {
			return true
		}
	}
	return false
}

// see SCENARIOS VF-47
func TestVerifyHelperCallForms(t *testing.T) {
	const wt = "/wt"
	tools := verify.Tools(vSkill, wt)
	cases := []struct {
		name, call string
		allowed    bool
	}{
		{"VF-47_cd_then_git_push_stays_refused", "cd /wt && git push origin main", false},
		{"VF-47_cd_then_git_commit_stays_refused", "cd /wt && git commit -m x", false},
		{"VF-47_cd_then_gh_stays_refused", "cd /wt && gh pr merge 42", false},
		{"VF-47_sudo_stays_refused", "sudo .claude/skills/verify-web/helpers/start.sh", false},
		{"VF-47_kill_after_a_helper_stays_refused", "bash .claude/skills/verify-web/helpers/stop.sh; kill 1", false},
		{"VF-47_pkill_stays_refused", "pkill fanind", false},
		{"VF-47_rm_after_a_helper_stays_refused", ".claude/skills/verify-web/helpers/start.sh && rm -rf web", false},
		{"VF-47_git_push_past_an_assignment_stays_refused", "cd /wt && GIT_DIR=x git push", false},
		{"VF-47_cd_outside_the_worktree_is_refused", "cd /tmp && bash .claude/skills/verify-web/helpers/start.sh",
			false},
		{"VF-47_another_skill's_helper_is_refused", "bash .claude/skills/verify-api/helpers/start.sh", false},
		{"VF-47_an_assignment_prefix_is_refused_so_fanin_sets_EVIDENCE_DIR",
			"EVIDENCE_DIR=/ev bash .claude/skills/verify-web/helpers/start.sh", false},
		{"VF-47_export_is_refused_so_fanin_sets_EVIDENCE_DIR",
			"export EVIDENCE_DIR=/ev && bash .claude/skills/verify-web/helpers/start.sh", false},
		{"VF-47_cd_then_bash_relative", "cd /wt && bash .claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_cd_with_a_trailing_slash_then_direct",
			"cd /wt/ && .claude/skills/verify-web/helpers/start.sh --port 0", true},
		{"VF-47_cd_then_bash_absolute", "cd /wt && bash /wt/.claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_cd_then_direct_absolute_two_levels_deep",
			"cd /wt && /wt/.claude/skills/verify-web/helpers/sub/deep/run.sh login", true},
		{"VF-47_bash_relative", "bash .claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_bash_relative_deeper", "bash .claude/skills/verify-web/helpers/sub/drive.sh login", true},
		{"VF-47_direct_relative", ".claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_direct_dot_relative", "./.claude/skills/verify-web/helpers/sub/start.sh", true},
		{"VF-47_bash_absolute", "bash /wt/.claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_direct_absolute", "/wt/.claude/skills/verify-web/helpers/start.sh", true},
		{"VF-47_helper_piped_into_an_allowed_tool", "bash .claude/skills/verify-web/helpers/start.sh | cat", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cliAllows(c.call, wt, tools, verify.DeniedTools); got != c.allowed {
				t.Errorf("claude allows %q = %v, want %v; rules %q, bans %q", c.call, got, c.allowed, tools,
					verify.DeniedTools)
			}
		})
	}
}

// see SCENARIOS VF-47
func TestVerifyRunNeedsNoAssignmentOrCd(t *testing.T) {
	r := newRig(t)
	var env []string
	var stdin string
	inner := r.runner.claude
	r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		env, stdin = c.Env, string(c.Stdin)
		return inner(c)
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	t.Run("VF-47_the_run_gets_EVIDENCE_DIR_from_fanin", func(t *testing.T) {
		want := verify.EvidenceEnv + "=" + r.req.Evidence
		if !strings.Contains(strings.Join(env, "\n"), want) {
			t.Errorf("env = %q, want it to hold %q", env, want)
		}
	})
	t.Run("VF-47_the_prompt_names_the_call_forms", func(t *testing.T) {
		for _, want := range []string{"current directory is already the worktree", "without cd",
			".claude/skills/" + vSkill + "/helpers/", verify.EvidenceEnv + " is set", "no VAR=value prefix",
			"no export", "absolute path"} {
			if !strings.Contains(stdin, want) {
				t.Errorf("prompt lacks %q:\n%s", want, stdin)
			}
		}
	})
}

// see SCENARIOS VF-48
func TestVerifyDeniedCallIsKeptWhole(t *testing.T) {
	long := "cd /srv/wt/fanin-verify-42 && EVIDENCE_DIR=/var/lib/fanind/runs/r-9/evidence bash " +
		".claude/skills/verify-web/helpers/start.sh " + strings.Repeat("--flag ", 40)
	huge := "bash .claude/skills/verify-web/helpers/start.sh " + strings.Repeat("x", 2*verify.DeniedCallCap)
	cases := []struct {
		name, call, want string
	}{
		{"VF-48_a_call_below_the_cap_is_kept_whole", long, strings.TrimSpace(long)},
		{"VF-48_a_call_over_the_cap_is_cut_to_it", huge, huge[:verify.DeniedCallCap]},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				r.writeRun(`{"verdict":"skill_broken","reasons":["start.sh failed"]}`, "")
				return runtime.Result{Stdout: []byte(`{"is_error":false,"result":"blocked","permission_denials":` +
					`[{"tool_name":"Bash","tool_input":{"command":"` + c.call + `"}}]}`)}, nil
			}
			_, err := r.verify()
			if !errors.Is(err, verify.ErrPermissionDenied) {
				t.Fatalf("err = %v, want ErrPermissionDenied", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v\nwant it to hold the refused call %q", err, c.want)
			}
			if strings.Contains(err.Error(), c.call) && len(c.call) > verify.DeniedCallCap {
				t.Errorf("err holds the call past %d characters", verify.DeniedCallCap)
			}
		})
	}
}
