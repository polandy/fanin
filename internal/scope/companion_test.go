package scope_test

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/scope"
)

const (
	schemaFile     = "config/schema/forges.schema.json"
	configGo       = "internal/config/config.go"
	userDoc        = "docs/user/configuration.md"
	schemaRule     = "scope_companions internal/config/** -> config/schema/**"
	newGo          = "internal/config/new.go"
	workflowFile   = ".github/workflows/ci.yml"
	claudeSettings = ".claude/settings.json"
)

// companionFacts is a task owning internal/config/ whose request another started task holds.
func companionFacts(paths ...string) scope.WidenFacts {
	return scope.WidenFacts{Paths: paths, Allowed: []string{"internal/config/"}, Others: [][]string{paths}, Enabled: true,
		Companions: &scope.CompanionFacts{
			Rules:     []scope.CompanionRule{{When: "internal/config/**", Allow: "config/schema/**"}},
			BaseFiles: []string{configGo, schemaFile, userDoc, "internal/api/api.go", "docs/dev/plan.md"}}}
}

// see SCENARIOS SC-37, SC-38
func TestCheckWidenCompanions(t *testing.T) {
	const apiNew, apiFile = "internal/api/new.go", "internal/api/api.go"
	tests := []struct {
		name  string
		paths []string
		edit  func(f *scope.WidenFacts)
		want  scope.Refusal
		// rule is the rule of the one companion of a pass.
		rule string
	}{
		{"SC-37 a held file of a matching rule passes", []string{schemaFile}, nil, "", schemaRule},
		{"SC-37 a when glob inside a wider entry passes", []string{schemaFile},
			func(f *scope.WidenFacts) { f.Allowed = []string{"internal/"} }, "", schemaRule},
		{"SC-37 a when glob that matches nothing the task owns", []string{schemaFile},
			func(f *scope.WidenFacts) { f.Allowed = []string{"internal/api/"} }, scope.RefusedOtherTask, ""},
		{"SC-37 without the companion facts", []string{schemaFile},
			func(f *scope.WidenFacts) { f.Companions = nil }, scope.RefusedOtherTask, ""},
		{"SC-37 one held file without a rule", []string{schemaFile, apiFile}, nil, scope.RefusedOtherTask, ""},
		{"SC-37 one workflow file", []string{schemaFile, workflowFile}, nil, scope.RefusedWorkflow, ""},
		{"SC-37 one protected file", []string{schemaFile, "Makefile"}, nil, scope.RefusedProtected, ""},
		{"SC-37 a guard path", []string{schemaFile},
			func(f *scope.WidenFacts) { f.GuardPaths = []string{schemaFile} }, scope.RefusedGuard, ""},
		{"SC-37 a question on a held file passes", []string{schemaFile},
			func(f *scope.WidenFacts) { f.Question = true }, "", schemaRule},
		{"SC-37 a question on a held glob", []string{"config/schema/*.json"},
			func(f *scope.WidenFacts) { f.Question = true }, scope.RefusedOtherTask, ""},
		{"SC-39 the cap still counts companions", []string{schemaFile},
			func(f *scope.WidenFacts) { f.SelfWidened = scope.MaxSelfWidened }, scope.RefusedSelfCap, ""},
		{"SC-38 a file a blocker names", []string{apiFile},
			func(f *scope.WidenFacts) { f.Companions.Blockers = []string{"stale", "see `internal/api/api.go:12`."} }, "",
			scope.CompanionReviewBlocker},
		{"SC-38 a blocker's sentence end", []string{apiFile},
			func(f *scope.WidenFacts) { f.Companions.Blockers = []string{"fix internal/api/api.go."} }, "",
			scope.CompanionReviewBlocker},
		{"SC-38 a blocker names a longer path only", []string{apiFile},
			func(f *scope.WidenFacts) {
				f.Companions.Blockers = []string{"x/internal/api/api.go", "internal/api/api.go.bak internal/api/api.golden"}
			}, scope.RefusedOtherTask, ""},
		{"SC-38 a protected file a blocker names", []string{claudeSettings},
			func(f *scope.WidenFacts) { f.Companions.Blockers = []string{claudeSettings} }, scope.RefusedProtected, ""},
		{"SC-38 an owner path a blocker names", []string{apiFile},
			func(f *scope.WidenFacts) {
				f.Companions.Blockers, f.Companions.OwnerPaths = []string{apiFile}, []string{"internal/api/"}
			}, scope.RefusedOwnerPath, ""},
		{"SC-38 a new file beside an owned one", []string{newGo},
			func(f *scope.WidenFacts) { f.Allowed = []string{configGo} }, "", scope.CompanionNewFile},
		{"SC-38 a new file on the owner-path list", []string{newGo},
			func(f *scope.WidenFacts) {
				f.Allowed, f.Companions.OwnerPaths = []string{configGo}, []string{newGo}
			}, scope.RefusedOwnerPath, ""},
		{"SC-38 the same path once the base has it", []string{newGo},
			func(f *scope.WidenFacts) {
				f.Allowed = []string{configGo}
				f.Companions.BaseFiles = append(f.Companions.BaseFiles, newGo)
			}, scope.RefusedOtherTask, ""},
		{"SC-38 a new file where the task owns nothing", []string{apiNew}, nil, scope.RefusedOtherTask, ""},
		{"SC-38 a new workflow file", []string{".github/workflows/new.yml"}, nil, scope.RefusedWorkflow, ""},
		{"SC-38 the test of an owned file", []string{"internal/api/api_test.go"},
			func(f *scope.WidenFacts) {
				f.Allowed = []string{apiFile}
				f.Companions.BaseFiles = append(f.Companions.BaseFiles, "internal/api/api_test.go")
			}, "", scope.CompanionTestSibling},
		{"SC-38 a user doc of a code task", []string{userDoc}, nil, "", scope.CompanionOwnDocs},
		{"SC-38 a user doc of a task that names a new code file", []string{userDoc},
			func(f *scope.WidenFacts) { f.Allowed = []string{"internal/x/x.go"} }, "", scope.CompanionOwnDocs},
		{"SC-38 a user doc of a task without code", []string{userDoc},
			func(f *scope.WidenFacts) { f.Allowed = []string{"docs/dev/"} }, scope.RefusedOtherTask, ""},
		{"SC-38 another doc of a code task", []string{"docs/dev/plan.md"}, nil, scope.RefusedOtherTask, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := companionFacts(tt.paths...)
			if tt.edit != nil {
				tt.edit(&f)
			}
			if got := scope.CheckWiden(f); got != tt.want {
				t.Fatalf("CheckWiden = %q, want %q", got, tt.want)
			}
			if tt.rule == "" {
				return
			}
			if d := cmp.Diff([]scope.Companion{{Path: tt.paths[0], Rule: tt.rule}}, f.TakenCompanions()); d != "" {
				t.Errorf("TakenCompanions (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS SC-41 to SC-45
func TestCheckWidenStartedHolders(t *testing.T) {
	const file, other = "internal/api/api.go", "internal/api/new.go"
	glob := []string{"internal/**"}
	tests := []struct {
		name    string
		paths   []string
		holders []scope.StartedHolder
		edit    func(f *scope.WidenFacts)
		want    scope.Refusal
		// globbed are the files that pass although a glob covers them.
		globbed []string
	}{
		{"SC-41 a glob alone holds nothing", []string{file}, []scope.StartedHolder{{Allowed: glob, Changed: []string{other}}},
			nil, "", []string{file}},
		{"SC-41 a directory alone holds nothing", []string{file}, []scope.StartedHolder{{Allowed: []string{"internal/api/"}}},
			nil, "", []string{file}},
		{"SC-41 a file no holder covers", []string{file}, []scope.StartedHolder{{Allowed: []string{"web/"}, Unread: true}},
			nil, "", nil},
		{"SC-41 a companion the holder changed passes", []string{schemaFile},
			[]scope.StartedHolder{{Allowed: []string{"config/"}, Changed: []string{schemaFile}}}, nil, "", nil},
		{"SC-41 without the companion facts", []string{file}, []scope.StartedHolder{{Allowed: glob}},
			func(f *scope.WidenFacts) { f.Companions = nil }, scope.RefusedOtherTask, []string{file}},
		{"SC-42 one of two files is changed", []string{file, other},
			[]scope.StartedHolder{{Allowed: glob, Changed: []string{other}}}, nil, scope.RefusedOtherTask, []string{file}},
		{"SC-42 the second holder changed it", []string{file},
			[]scope.StartedHolder{{Allowed: glob}, {Allowed: glob, Changed: []string{file}}}, nil, scope.RefusedOtherTask, nil},
		{"SC-43 an entry names it beside a glob", []string{file},
			[]scope.StartedHolder{{Allowed: append(slices.Clone(glob), file), Unread: true}}, nil, scope.RefusedOtherTask, nil},
		{"SC-44 an unreadable diff wins over a named file", []string{file},
			[]scope.StartedHolder{{Allowed: []string{file}}, {Allowed: glob, Unread: true}}, nil, scope.RefusedUnreadable, nil},
		{"SC-44 a companion needs no diff", []string{schemaFile},
			[]scope.StartedHolder{{Allowed: []string{"config/"}, Unread: true}}, nil, "", nil},
		{"SC-45 a covered owner path", []string{file}, []scope.StartedHolder{{Allowed: glob}},
			func(f *scope.WidenFacts) { f.Companions.OwnerPaths = []string{"internal/api/"} }, scope.RefusedOwnerPath,
			[]string{file}},
		{"SC-45 a covered protected path", []string{"Makefile"}, []scope.StartedHolder{{Allowed: []string{"**"}}}, nil,
			scope.RefusedProtected, []string{"Makefile"}},
	}
	for _, tt := range tests {
		for _, question := range []bool{false, true} {
			t.Run(tt.name, func(t *testing.T) {
				f := companionFacts(tt.paths...)
				f.Others, f.Started, f.Question = nil, tt.holders, question
				if tt.edit != nil {
					tt.edit(&f)
				}
				if got := scope.CheckWiden(f); got != tt.want {
					t.Errorf("CheckWiden = %q, want %q", got, tt.want)
				}
				if got := f.GlobOnly(); !slices.Equal(got, tt.globbed) {
					t.Errorf("GlobOnly = %q, want %q", got, tt.globbed)
				}
			})
		}
	}
}
