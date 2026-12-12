package scope_test

import (
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/scope"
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
