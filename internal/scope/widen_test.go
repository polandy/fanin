package scope_test

import (
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/scope"
)

const (
	docsDev  = "docs/dev/"
	makefile = "Makefile"
	sweepDoc = "docs/dev/spec/sweep.md"
	srcFile  = "internal/a.go"
	docA     = "docs/dev/a.md"
	codecov  = "codecov.yml"
)

// see SCENARIOS SC-4, SC-5
func TestCheckWidenSC4(t *testing.T) {
	plain := []string{"docs/user/operation.md", "internal/sched/scope.go"}
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "d" + strconv.Itoa(i) + "/f.go"
		}
		return out
	}
	base := func() scope.WidenFacts {
		return scope.WidenFacts{Paths: plain, Allowed: []string{"cmd/"}, Enabled: true}
	}
	tests := []struct {
		name string
		edit func(f *scope.WidenFacts)
		want scope.Refusal
	}{
		{"SC-4 two plain files pass", func(*scope.WidenFacts) {}, ""},
		{"SC-5 switched off", func(f *scope.WidenFacts) { f.Enabled = false }, scope.RefusedOff},
		{"SC-32 docs files pass while switched off", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths = false, []string{sweepDoc, "docs/dev/scenarios/SW.md", "docs/user/a.md"}
		}, ""},
		{"SC-32 a docs file and a source file stay off", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths = false, []string{sweepDoc, srcFile}
		}, scope.RefusedOff},
		{"SC-32 a docs file under a guard path is refused", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths, f.GuardPaths = false, []string{sweepDoc}, []string{"docs/dev/spec/**"}
		}, scope.RefusedOff},
		{"SC-32 a docs glob stays off", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths = false, []string{"docs/dev/**"}
		}, scope.RefusedOff},
		{"SC-32 a docs file of another open task is refused", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths, f.Others = false, []string{docA}, [][]string{{docA}}
		}, scope.RefusedOtherTask},
		{"SC-32 a path outside docs/dev and docs/user stays off", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths = false, []string{"docs/note.md"}
		}, scope.RefusedOff},
		{"SC-33 a claude hook is protected on a push too", func(f *scope.WidenFacts) {
			f.Paths = []string{".claude/hooks/pre-push.sh"}
		}, scope.RefusedProtected},
		{"SC-33 a feature map passes", func(f *scope.WidenFacts) {
			f.Paths = []string{".claude/skills/verify-a/features/b.md"}
		}, ""},
		{"SC-33 a feature map passes with auto widen off", func(f *scope.WidenFacts) {
			f.Enabled, f.Paths = false, []string{".claude/skills/verify-a/features/b.md"}
		}, ""},
		{"SC-5 no path", func(f *scope.WidenFacts) { f.Paths = nil }, scope.RefusedNotFile},
		{"SC-5 glob", func(f *scope.WidenFacts) { f.Paths = []string{"docs/*.md"} }, scope.RefusedNotFile},
		{"SC-5 directory", func(f *scope.WidenFacts) { f.Paths = []string{"docs/"} }, scope.RefusedNotFile},
		{"SC-5 invalid path", func(f *scope.WidenFacts) { f.Paths = []string{"../a.go"} }, scope.RefusedNotFile},
		{"SC-5 guard path", func(f *scope.WidenFacts) { f.GuardPaths = []string{"docs/user/**"} }, scope.RefusedGuard},
		{"SC-5 workflow file", func(f *scope.WidenFacts) { f.Paths = []string{".github/workflows/ci.yml"} },
			scope.RefusedWorkflow},
		{"SC-5 gitea workflow file", func(f *scope.WidenFacts) { f.Paths = []string{".gitea/workflows/ci.yml"} },
			scope.RefusedWorkflow},
		{"SC-5 another open task's scope", func(f *scope.WidenFacts) {
			f.Others = [][]string{{"cmd/"}, {"docs/user/operation.md"}}
		}, scope.RefusedOtherTask},
		{"SC-5 over the self-widened cap", func(f *scope.WidenFacts) { f.SelfWidened = scope.MaxSelfWidened - 1 },
			scope.RefusedSelfCap},
		{"SC-4 exactly the self-widened cap", func(f *scope.WidenFacts) { f.SelfWidened = scope.MaxSelfWidened - 2 },
			""},
		{"SC-5 over the entry cap", func(f *scope.WidenFacts) {
			f.Allowed, f.Paths = many(scope.MaxPaths-1), []string{"a/x.go", "b/y.go"}
		},
			scope.RefusedEntryCap},
		{"SC-30 a question's directory passes", func(f *scope.WidenFacts) {
			f.Question, f.Paths = true, []string{docsDev, "internal/owner/*.go"}
		}, ""},
		{"SC-30 a directory outside a question is still refused", func(f *scope.WidenFacts) {
			f.Paths = []string{docsDev}
		}, scope.RefusedNotFile},
		{"SC-30 a question's protected file among plain ones", func(f *scope.WidenFacts) {
			f.Question, f.Paths = true, []string{docsDev, makefile}
		}, scope.RefusedProtected},
		{"SC-30 a question's guard directory", func(f *scope.WidenFacts) {
			f.Question, f.Paths, f.GuardPaths = true, []string{"docs/"}, []string{"docs/user/**"}
		}, scope.RefusedProtected},
		{"SC-30 a question's other open task", func(f *scope.WidenFacts) {
			f.Question, f.Paths, f.Others = true, []string{docsDev}, [][]string{{docA}}
		}, scope.RefusedOtherTask},
		{"SC-4 a path already allowed counts nothing", func(f *scope.WidenFacts) {
			f.Allowed = append(many(scope.MaxPaths-2), plain[0])
			f.SelfWidened = scope.MaxSelfWidened - 1
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := base()
			tt.edit(&f)
			if got := scope.CheckWiden(f); got != tt.want {
				t.Errorf("CheckWiden = %q, want %q", got, tt.want)
			}
		})
	}
}

// see SCENARIOS SC-4
func TestAddedSC4(t *testing.T) {
	got := scope.Added([]string{internalDir, readme}, []string{readme, aGo, aGo, "internal/x.go"})
	if len(got) != 1 || got[0] != aGo {
		t.Errorf("Added = %v, want [%s]", got, aGo)
	}
}

// see SCENARIOS SC-30
func TestProtectedSC30(t *testing.T) {
	tests := []struct {
		name  string
		paths []string
		guard []string
		want  []string
	}{
		{"plain files", []string{aGo, "docs/dev/x.md"}, nil, nil},
		{"workflow", []string{".github/workflows/ci.yml"}, nil, []string{".github/workflows/ci.yml"}},
		{"gitea directory", []string{".gitea/"}, nil, []string{".gitea/"}},
		{"verify script", []string{"scripts/verify.sh"}, nil, []string{"scripts/verify.sh"}},
		{"check script", []string{"scripts/check-no-sleeps.sh"}, nil, []string{"scripts/check-no-sleeps.sh"}},
		{"directory over scripts", []string{"scripts/"}, nil, []string{"scripts/"}},
		{"lint config", []string{".golangci.yml"}, nil, []string{".golangci.yml"}},
		{"secret", []string{"secrets/a.yaml", "deploy/server.pem", ".env.prod"}, nil,
			[]string{"secrets/a.yaml", "deploy/server.pem", ".env.prod"}},
		{"scope config", []string{".claude/settings.json"}, nil, []string{".claude/settings.json"}},
		{"guard glob over a directory", []string{"docs/"}, []string{"docs/user/**"}, []string{"docs/"}},
		{"guard file", []string{codecov}, []string{codecov}, []string{codecov}},
		{"feature map", []string{".claude/skills/verify-honeycomb/features/cull-grid.md"}, nil, nil},
		{"feature map glob", []string{".claude/skills/verify-honeycomb/features/*.md"}, nil,
			[]string{".claude/skills/verify-honeycomb/features/*.md"}},
		{"feature map under a guard", []string{".claude/skills/verify-a/features/b.md"},
			[]string{".claude/skills/**"}, []string{".claude/skills/verify-a/features/b.md"}},
		{"claude hook", []string{".claude/hooks/pre-push.sh"}, nil, []string{".claude/hooks/pre-push.sh"}},
		{"skill script", []string{".claude/skills/verify-a/run.sh"}, nil, []string{".claude/skills/verify-a/run.sh"}},
		{"one among many", []string{"a.go", "b.go", makefile, "c.go"}, nil, []string{makefile}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scope.Protected(tt.guard, tt.paths)
			if len(got) != len(tt.want) {
				t.Fatalf("Protected = %q, want %q", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("Protected = %q, want %q", got, tt.want)
				}
			}
		})
	}
}
