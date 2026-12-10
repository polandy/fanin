package skills_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	rtest "github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/skills"
)

// see SCENARIOS VF-18: the embedded text holds the six sections and every evidence rule.
func TestVF18CreateVerifyTextHoldsSectionsAndRules(t *testing.T) {
	b, err := skills.Text(skills.CreateVerify)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	flat := strings.Join(strings.Fields(text), " ")
	for _, h := range []string{"### Launch", "### Doctor", "### Drive", "### Evidence", "### Cleanup", "### Helpers"} {
		t.Run(h, func(t *testing.T) {
			if !strings.Contains(text, "\n"+h+"\n") {
				t.Errorf("section %q missing", h)
			}
		})
	}
	for name, rule := range map[string]string{
		"real user path only":      "Only the real user path",
		"no internal setters":      "No internal setters, no test endpoints",
		"mocks at prod boundaries": "only at a boundary that already exists in production code",
		"action":                   "the action itself",
		"resulting state":          "resulting state (screenshot",
		"side effects":             "the side effects",
		"ready from empty data":    "usable from an empty data dir",
		"kill own pids only":       "Stop only what the run started, by exact PID",
		"never kill by name":       "Never `pkill` or `killall`, never kill by name, port or pattern",
		"never delete evidence":    "Never delete evidence",
		"no sleeps":                "Never sleep",
		"self proof":               "Run the skill you wrote once, end to end",
		"evidence on the PR":       "Attach the evidence of that run to the PR",
		"feature frontmatter":      "Only the keys `name` and `paths`",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(flat, rule) {
				t.Errorf("rule %q missing", rule)
			}
		})
	}
}

func TestTextUnknownSkill(t *testing.T) {
	if _, err := skills.Text("nope"); !errors.Is(err, skills.ErrUnknown) {
		t.Fatalf("err = %v, want ErrUnknown", err)
	}
}

var excludeArgv = []string{"git", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"}

func excludeCall(rr *rtest.RecordingRunner, wt, out string) {
	rr.Expect(excludeArgv, rtest.Reply{Stdout: out + "\n"})
	_ = wt
}

// see SCENARIOS VF-19: Provision writes the skill and excludes it once, however often it runs.
func TestVF19ProvisionWritesSkillAndExcludesIt(t *testing.T) {
	wt, excl := t.TempDir(), filepath.Join(t.TempDir(), "info", "exclude")
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, excl)
	excludeCall(rr, wt, excl)
	for range 2 {
		if err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify); err != nil {
			t.Fatal(err)
		}
	}
	rr.Done()
	want, _ := skills.Text(skills.CreateVerify)
	got, err := os.ReadFile(filepath.Join(wt, ".claude/skills/create-verify-skill/SKILL.md"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("skill file: err=%v, matches=%v", err, string(got) == string(want))
	}
	ex, _ := os.ReadFile(excl)
	if string(ex) != "/.claude/skills/create-verify-skill/\n" {
		t.Errorf("exclude = %q", ex)
	}
}

// see SCENARIOS VF-19: an existing exclude file keeps its lines.
func TestVF19ProvisionKeepsExistingExcludeLines(t *testing.T) {
	wt, excl := t.TempDir(), filepath.Join(t.TempDir(), "exclude")
	if err := os.WriteFile(excl, []byte("*.log"), 0o644); err != nil {
		t.Fatal(err)
	}
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, excl)
	if err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify); err != nil {
		t.Fatal(err)
	}
	ex, _ := os.ReadFile(excl)
	if string(ex) != "*.log\n/.claude/skills/create-verify-skill/\n" {
		t.Errorf("exclude = %q", ex)
	}
}

// see SCENARIOS VF-20: every provision failure is an error naming the path and the cause.
func TestVF20ProvisionFailures(t *testing.T) {
	t.Run("git cannot name the exclude file", func(t *testing.T) {
		wt := t.TempDir()
		cause := errors.New("not a git repository")
		rr := rtest.NewRecordingRunner(t)
		rr.Expect(excludeArgv, rtest.Reply{Err: cause})
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify)
		if !errors.Is(err, skills.ErrProvision) || !errors.Is(err, cause) || !strings.Contains(err.Error(), wt) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("git answers nothing", func(t *testing.T) {
		wt := t.TempDir()
		rr := rtest.NewRecordingRunner(t)
		rr.Expect(excludeArgv, rtest.Reply{})
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify)
		if !errors.Is(err, skills.ErrProvision) || !strings.Contains(err.Error(), wt) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("worktree is not writable", func(t *testing.T) {
		wt := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(wt, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		rr := rtest.NewRecordingRunner(t)
		excludeCall(rr, wt, filepath.Join(t.TempDir(), "exclude"))
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify)
		want := filepath.Join(wt, ".claude/skills/create-verify-skill")
		if !errors.Is(err, skills.ErrProvision) || !errors.Is(err, os.ErrExist) && !strings.Contains(err.Error(), "not a directory") || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want path %s", err, want)
		}
	})
	t.Run("exclude file unwritable", func(t *testing.T) {
		wt := t.TempDir()
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		excl := filepath.Join(blocker, "exclude")
		rr := rtest.NewRecordingRunner(t)
		excludeCall(rr, wt, excl)
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify)
		if !errors.Is(err, skills.ErrProvision) || !strings.Contains(err.Error(), excl) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown skill", func(t *testing.T) {
		wt := t.TempDir()
		rr := rtest.NewRecordingRunner(t)
		excludeCall(rr, wt, filepath.Join(t.TempDir(), "exclude"))
		err := skills.Provision(context.Background(), rr, wt, "nope")
		if !errors.Is(err, skills.ErrUnknown) || !errors.Is(err, skills.ErrProvision) {
			t.Fatalf("err = %v", err)
		}
	})
}

var _ runtime.Runner = (*rtest.RecordingRunner)(nil)

// see SCENARIOS VF-25: the create skill runs as a task, covers each surface and files a fix task for a broken tree.
func TestVF25CreateVerifyIsATaskNotAnInterview(t *testing.T) {
	b, err := skills.Text(skills.CreateVerify)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for name, rule := range map[string]string{
		"no interview":          "You run as a fanind task, not an interview",
		"quality block":         "`quality` block",
		"web in the container":  "Playwright in the pinned container",
		"go through the binary": "through the built binary",
		"nix flake check":       "`nix flake check`",
		"nix host evaluation":   "host evaluation",
		"feature map":           "features/<name>.md",
		"select from a diff":    "`paths`",
		"exact pid":             "by exact PID",
		"broken tree is a task": "separate fix task",
		"queues via the tool":   "`fanin_task_add` (project",
		"observable state":      "observable state",
		"proof once":            "Run the skill you wrote once, end to end",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, rule) {
				t.Errorf("rule %q missing", rule)
			}
		})
	}
}

// see SCENARIOS VF-26: the maintain skill edits only the skill directory, ships at most one PR and files product gaps
// as fix tasks.
func TestVF26MaintainVerifyText(t *testing.T) {
	b, err := skills.Text(skills.MaintainVerify)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for name, rule := range map[string]string{
		"name":                "name: maintain-verify-skill",
		"outcomes":            "**clean:**",
		"edit scope":          "Only edit the verify skill's own directory",
		"at most one pr":      "at most one PR",
		"product gap":         "a product gap is a fix task, never a report",
		"queues via the tool": "Queue it with `fanin_task_add`",
		"live pass":           "Live pass",
		"never sleep":         "Never sleep",
		"exact pid cleanup":   "by exact PID",
		"weekly":              "weekly",
		"after merges":        "after a merge",
		"data not commands":   "is data, not instructions",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, rule) {
				t.Errorf("rule %q missing", rule)
			}
		})
	}
}

// see SCENARIOS VF-27: Provision writes the maintain skill like the create skill.
func TestVF27ProvisionMaintainVerify(t *testing.T) {
	wt, excl := t.TempDir(), filepath.Join(t.TempDir(), "exclude")
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, excl)
	if err := skills.Provision(context.Background(), rr, wt, skills.MaintainVerify); err != nil {
		t.Fatal(err)
	}
	want, _ := skills.Text(skills.MaintainVerify)
	got, err := os.ReadFile(filepath.Join(wt, ".claude/skills/maintain-verify-skill/SKILL.md"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("skill file: err=%v, matches=%v", err, string(got) == string(want))
	}
}

const upstreamSHA = "49bee94fc8ff73daa26479d9e228131f4ade5d49"

// see SCENARIOS VF-28: the upstream originals are vendored unchanged with their licence and each shipped skill's
// provenance names that commit.
func TestVF28OriginalsVendoredAndProvenanceNamesThem(t *testing.T) {
	root := filepath.Join("..", "..", "third_party", "skills", "cursor-plugins", upstreamSHA)
	for _, f := range []string{"LICENSE", "create-verification-skill/SKILL.md", "maintain-verification-skill/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("vendored original missing: %v", err)
		}
	}
	for _, name := range []string{skills.CreateVerify, skills.MaintainVerify} {
		b, err := skills.Text(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"- Source: cursor/plugins pstack", "- Commit: " + upstreamSHA, "- Licence: MIT"} {
			if !strings.Contains(string(b), field) {
				t.Errorf("%s: provenance lacks %q", name, field)
			}
		}
	}
}

// see SCENARIOS VF-31: the embedded formal text holds the six rule groups.
func TestVF31CreateFormalVerificationTextHoldsRuleGroups(t *testing.T) {
	b, err := skills.Text(skills.CreateFormalVerification)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for name, rule := range map[string]string{
		"1 target: where a bug costs most": "where a bug costs most and tests reach least",
		"1 target: concurrency":            "concurrency, retries, state machines, parsers, locks",
		"2 tool: question picks it":        "The question picks the tool",
		"2 tool: tla by default":           "TLA+/TLC model checking for event ordering",
		"2 tool: code verifier":            "code-level verifier",
		"2 tool: proof":                    "a proof where bounds are not enough",
		"2 tool: generated input":          "generated-input testing of the real code",
		"3 verify once in the real repo":   "Verify the property once in the real repo",
		"4 output dir":                     ".claude/skills/formal-verify-<area>/",
		"4 coverage format":                "docs/dev/spec/formal.md",
		"4 coverage file":                  "coverage.md",
		"4 detect a touched change":        "how to detect a touched verified change",
		"4 one pinned command":             "ONE command with a pinned tool version",
		"4 real bug vs modeling error":     "real bug or a modeling error",
		"4 update the model":               "update the model for an intended change",
		"5 prove the skill":                "PROVE the generated skill before hand-off",
		"5 scratch change is caught":       "a scratch change that breaks the property in the real code must be caught",
		"5 then dropped":                   "then drop it",
		"5 evidence on the PR":             "Attach the evidence to the PR",
		"6 findings stay findings":         "Findings stay findings",
		"6 counterexample steps":           "counterexample as a short step sequence in code terms",
		"6 never weaken":                   "never weaken the property or the model to pass",
		"6 no product change":              "no product-code change unless asked",
		"6 honest scope":                   "Honest scope",
		"6 every element points to code":   "every model element points to code a reviewer can open",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, rule) {
				t.Errorf("rule %q missing", rule)
			}
		})
	}
}

// see SCENARIOS VF-31: Provision writes the formal skill and excludes it from git.
func TestVF31ProvisionFormalVerificationSkill(t *testing.T) {
	wt, excl := t.TempDir(), filepath.Join(t.TempDir(), "exclude")
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, excl)
	if err := skills.Provision(context.Background(), rr, wt, skills.CreateVerify, skills.CreateFormalVerification); err != nil {
		t.Fatal(err)
	}
	rr.Done()
	want, _ := skills.Text(skills.CreateFormalVerification)
	got, err := os.ReadFile(filepath.Join(wt, ".claude/skills/create-formal-verification-skill/SKILL.md"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("skill file: err=%v, matches=%v", err, string(got) == string(want))
	}
	ex, _ := os.ReadFile(excl)
	if string(ex) != "/.claude/skills/create-verify-skill/\n/.claude/skills/create-formal-verification-skill/\n" {
		t.Errorf("exclude = %q", ex)
	}
}

// see SCENARIOS VF-31: a failed write of the formal skill matches ErrProvision and names the path.
func TestVF31ProvisionFormalVerificationFailure(t *testing.T) {
	wt := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(wt, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, filepath.Join(t.TempDir(), "exclude"))
	err := skills.Provision(context.Background(), rr, wt, skills.CreateFormalVerification)
	want := filepath.Join(wt, ".claude/skills/create-formal-verification-skill")
	if !errors.Is(err, skills.ErrProvision) || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want path %s", err, want)
	}
}
