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
func TestVF18CreateVerificationTextHoldsSectionsAndRules(t *testing.T) {
	b, err := skills.Text(skills.CreateVerification)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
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
		"ready from empty data":    "usable from\nan empty data dir",
		"kill own pids only":       "Kill only the PIDs the run started",
		"never kill by name":       "never `pkill` or kill by\nname or port",
		"never delete evidence":    "Never delete evidence",
		"self proof":               "Run the skill you wrote once, end to end",
		"evidence on the PR":       "Attach the evidence of that run to the PR",
		"feature frontmatter":      "Only the keys `name` and `paths`",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, rule) {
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

func excludeCall(rr *rtest.RecordingRunner, wt, out string) {
	rr.Expect([]string{"git", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"}, rtest.Reply{Stdout: out + "\n"})
	_ = wt
}

// see SCENARIOS VF-19: Provision writes the skill and excludes it once, however often it runs.
func TestVF19ProvisionWritesSkillAndExcludesIt(t *testing.T) {
	wt, excl := t.TempDir(), filepath.Join(t.TempDir(), "info", "exclude")
	rr := rtest.NewRecordingRunner(t)
	excludeCall(rr, wt, excl)
	excludeCall(rr, wt, excl)
	for range 2 {
		if err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification); err != nil {
			t.Fatal(err)
		}
	}
	rr.Done()
	want, _ := skills.Text(skills.CreateVerification)
	got, err := os.ReadFile(filepath.Join(wt, ".claude/skills/create-verification-skill/SKILL.md"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("skill file: err=%v, matches=%v", err, string(got) == string(want))
	}
	ex, _ := os.ReadFile(excl)
	if string(ex) != "/.claude/skills/create-verification-skill/\n" {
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
	if err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification); err != nil {
		t.Fatal(err)
	}
	ex, _ := os.ReadFile(excl)
	if string(ex) != "*.log\n/.claude/skills/create-verification-skill/\n" {
		t.Errorf("exclude = %q", ex)
	}
}

// see SCENARIOS VF-20: every provision failure is an error naming the path and the cause.
func TestVF20ProvisionFailures(t *testing.T) {
	t.Run("git cannot name the exclude file", func(t *testing.T) {
		wt := t.TempDir()
		cause := errors.New("not a git repository")
		rr := rtest.NewRecordingRunner(t)
		rr.Expect([]string{"git", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"}, rtest.Reply{Err: cause})
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification)
		if !errors.Is(err, skills.ErrProvision) || !errors.Is(err, cause) || !strings.Contains(err.Error(), wt) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("git answers nothing", func(t *testing.T) {
		wt := t.TempDir()
		rr := rtest.NewRecordingRunner(t)
		rr.Expect([]string{"git", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"}, rtest.Reply{})
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification)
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
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification)
		want := filepath.Join(wt, ".claude/skills/create-verification-skill")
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
		err := skills.Provision(context.Background(), rr, wt, skills.CreateVerification)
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
