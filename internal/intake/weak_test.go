package intake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	kindWeak   = "local"
	aliasSmall = "small"
	weakMax    = 2
	weakPath   = "internal/fetch/fetch.go"
	fetchDir   = "internal/fetch/"
)

// readyText passes every check of a weak kind.
const readyText = "Add the retry to the fetcher so a timeout is tried again before it fails the task.\n" +
	"Tests: a table test in internal/fetch/fetch_test.go.\n" +
	"Docs: update docs/dev/spec/fetch.md.\n" +
	"Recommended model: sonnet (small and bounded)."

// weakService has the project on projectKind; edit changes the config.
func weakService(t *testing.T, projectKind string, edit func(*config.Config)) (*Service, *store.Store) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	cfg := testConfig()
	cfg.WorkerKinds[kindWeak] = config.WorkerKind{Runtime: config.RuntimeHerdr, Models: []string{aliasSmall},
		DefaultModel: aliasSmall, Endpoint: &config.Endpoint{}}
	cfg.Projects[0].WorkerKind = projectKind
	cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin, WeakMaxPaths: weakMax}
	if edit != nil {
		edit(&cfg)
	}
	return New(cfg, st), st
}

func strictIntake(c *config.Config) { c.Projects[0].Intake.Strict = true }

type weakCase struct {
	name  string
	text  string
	paths []string
	code  string
	// strongToo reports that a strong kind draws the finding as a warning too.
	strongToo bool
}

func weakCases() []weakCase {
	drop := func(line string) string { return strings.Replace(readyText, line, "", 1) }
	ok := []string{weakPath}
	return []weakCase{
		{"no_allowed_paths", readyText, nil, WarnNoScope, true},
		{"short_text", "Tests: a_test.go\nDocs: y\nRecommended model: sonnet", ok, WarnShortText, true},
		{"no_tests", strings.ReplaceAll(readyText, "Tests: a table test in", "Check:"), ok, WarnNoTests, true},
		{"no_docs", drop("Docs: update docs/dev/spec/fetch.md.\n"), ok, WarnNoDocs, true},
		{"no_recommended_model", drop("Recommended model: sonnet (small and bounded)."), ok, WarnNoModel, true},
		{"too_wide_count", readyText, []string{"a/x.go", "b/x.go", "c/x.go"}, WarnTooWide, false},
		{"too_wide_glob", readyText, []string{"internal/fetch/**"}, WarnTooWide, false},
		{"too_wide_directory", readyText, []string{fetchDir}, WarnTooWide, false},
		{"too_wide_typed_glob", readyText, []string{"internal/**/*.go"}, WarnTooWide, false},
		{"too_wide_star", readyText, []string{"internal/fetch/*"}, WarnTooWide, false},
		{"too_wide_extension", readyText, []string{"internal/fetch/*.go"}, WarnTooWide, false},
		{"no_test_target", drop(" in internal/fetch/fetch_test.go"), ok, WarnNoTestTarget, false},
	}
}

func TestWeakKindFindingsIN31(t *testing.T) {
	ctx := context.Background()
	for _, tc := range weakCases() {
		t.Run("IN-31_weak_"+tc.name, func(t *testing.T) {
			svc, st := weakService(t, kindClaude, nil)
			r := acceptReq(tc.text, tc.paths...)
			r.Worker = kindWeak
			_, err := svc.Enqueue(ctx, r)
			var thin *ThinError
			if !errors.As(err, &thin) || !errors.Is(err, ErrInvalid) || !slices.Contains(thinCodes(thin.Warnings), tc.code) {
				t.Fatalf("Enqueue = %v; want a refusal naming %s", err, tc.code)
			}
			for _, part := range []string{tc.code, kindWeak, "such as " + config.DefaultWorkerKind, "split"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q lacks %q", err, part)
				}
			}
			if ts := openTasks(t, st); len(ts) != 0 {
				t.Errorf("tasks = %v; want none", ts)
			}
		})
		t.Run("IN-31_strong_"+tc.name, func(t *testing.T) {
			svc, _ := weakService(t, kindClaude, nil)
			got, err := svc.Enqueue(ctx, acceptReq(tc.text, tc.paths...))
			if err != nil {
				t.Fatalf("Enqueue = %v; want the task", err)
			}
			codes := thinCodes(got.Warnings)
			if slices.Contains(codes, tc.code) != tc.strongToo || slices.Contains(codes, WarnRerouted) {
				t.Errorf("warnings = %v; want %s: %v and no reroute", codes, tc.code, tc.strongToo)
			}
		})
	}
	for _, p := range []string{"pkg/test_a.py", "pkg/a_test.py", "pkg/a.test.js", "pkg/*_test.go", "pkg/test_*.py"} {
		t.Run("IN-31_a_test_file_is_no_production_path_"+p, func(t *testing.T) {
			svc, _ := weakService(t, kindClaude, nil)
			r := thinReq(readyText, "a.py", "b.py", p)
			r.Worker = kindWeak
			if _, err := svc.Enqueue(ctx, r); err != nil {
				t.Errorf("Enqueue = %v; want %s not counted", err, p)
			}
		})
	}
	t.Run("IN-31_a_ready_task_queues_on_the_weak_kind", func(t *testing.T) {
		svc, _ := weakService(t, kindClaude, nil)
		r := thinReq(readyText, weakPath, "internal/fetch/fetch_test.go", "docs/dev/spec/fetch.md", "docs/**")
		r.Worker = kindWeak
		got, err := svc.Enqueue(ctx, r)
		if err != nil || got.WorkerKind != kindWeak || len(got.Warnings) != 0 {
			t.Fatalf("Enqueue = %q %v, %v; want it on %s without warnings", got.WorkerKind, got.Warnings, err, kindWeak)
		}
	})
	t.Run("IN-31_the_dry_run_of_a_named_weak_kind_cannot_be_accepted", func(t *testing.T) {
		svc, _ := weakService(t, kindClaude, nil)
		r := thinReq(readyText, "internal/fetch/**")
		r.Worker = kindWeak
		got, err := svc.Check(ctx, r)
		if err != nil || !got.Strict || got.Weak != kindWeak {
			t.Fatalf("Check = %+v, %v; want strict for %s", got, err, kindWeak)
		}
		if err := got.Refusal(true); err == nil || !strings.Contains(err.Error(), "split") {
			t.Errorf("Refusal(true) = %v; want the weak refusal", err)
		}
	})
}

func TestWeakKindRerouteIN32(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-32_a_ready_task_stays_on_the_project_kind", func(t *testing.T) {
		svc, _ := weakService(t, kindWeak, nil)
		got, err := svc.Enqueue(ctx, thinReq(readyText, weakPath))
		if err != nil || got.WorkerKind != "" || len(got.Warnings) != 0 {
			t.Fatalf("Enqueue = %q %v, %v; want the project's kind", got.WorkerKind, got.Warnings, err)
		}
	})
	t.Run("IN-32_strict_still_refuses_a_thin_task", func(t *testing.T) {
		svc, st := weakService(t, kindWeak, strictIntake)
		_, err := svc.Enqueue(ctx, acceptReq(readyText))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "intake.strict") || len(openTasks(t, st)) != 0 {
			t.Fatalf("Enqueue = %v; want the strict refusal", err)
		}
	})
	t.Run("IN-32_strict_reroutes_for_a_weak_only_finding", func(t *testing.T) {
		svc, _ := weakService(t, kindWeak, strictIntake)
		got, err := svc.Enqueue(ctx, thinReq(readyText, "internal/fetch/**"))
		if err != nil || got.WorkerKind != config.DefaultWorkerKind {
			t.Fatalf("Enqueue = %q, %v; want %s", got.WorkerKind, err, config.DefaultWorkerKind)
		}
	})
	for _, tc := range []struct {
		name  string
		model string
		edit  func(*config.Config)
	}{
		{name: "the_submitter_named_its_model", model: aliasSmall},
		{name: "the_default_kind_is_weak", edit: func(c *config.Config) {
			k := c.WorkerKinds[config.DefaultWorkerKind]
			k.Weak = new(true)
			c.WorkerKinds[config.DefaultWorkerKind] = k
		}},
		{name: "no_default_kind", edit: func(c *config.Config) {
			delete(c.WorkerKinds, config.DefaultWorkerKind)
		}},
	} {
		t.Run("IN-32_refused_when_"+tc.name, func(t *testing.T) {
			svc, st := weakService(t, kindWeak, tc.edit)
			r := acceptReq(readyText, "internal/fetch/**")
			r.Model = tc.model
			_, err := svc.Enqueue(ctx, r)
			var thin *ThinError
			if !errors.As(err, &thin) || thin.Weak != kindWeak || len(openTasks(t, st)) != 0 {
				t.Fatalf("Enqueue = %v; want the weak refusal", err)
			}
			suggests := strings.Contains(err.Error(), "such as "+config.DefaultWorkerKind)
			if suggests != (tc.model != "") || !strings.Contains(err.Error(), "split") {
				t.Errorf("error %q; suggests %s: %v", err, config.DefaultWorkerKind, suggests)
			}
		})
	}
	t.Run("IN-31_a_weak_default_kind_is_not_suggested_to_itself", func(t *testing.T) {
		svc, _ := weakService(t, kindWeak, func(c *config.Config) {
			k := c.WorkerKinds[config.DefaultWorkerKind]
			k.Weak = new(true)
			c.WorkerKinds[config.DefaultWorkerKind] = k
		})
		r := thinReq(readyText, "internal/fetch/**")
		r.Worker = config.DefaultWorkerKind
		err := svc.Lint(ctx, r)
		if err == nil || strings.Contains(err.Error(), "such as") || !strings.Contains(err.Error(), "split") {
			t.Errorf("Lint = %v; want the refusal without a suggested kind", err)
		}
	})
	t.Run("IN-32_an_unchecked_source_is_not_rerouted", func(t *testing.T) {
		svc, _ := weakService(t, kindWeak, nil)
		got, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: "fix it"})
		if err != nil || got.WorkerKind != "" || got.Warnings != nil {
			t.Fatalf("Enqueue = %q %v, %v; want it untouched", got.WorkerKind, got.Warnings, err)
		}
	})
	t.Run("IN-32_a_kind_that_is_not_weak_is_as_before", func(t *testing.T) {
		svc, _ := weakService(t, kindWeak, func(c *config.Config) {
			k := c.WorkerKinds[kindWeak]
			k.Weak = new(false)
			c.WorkerKinds[kindWeak] = k
		})
		got, err := svc.Enqueue(ctx, acceptReq(readyText, "internal/fetch/**"))
		want := []model.IntakeWarning(nil)
		if err != nil || got.WorkerKind != "" || len(got.Warnings) != len(want) {
			t.Fatalf("Enqueue = %q %v, %v; want no weak check", got.WorkerKind, got.Warnings, err)
		}
	})
}

// see SCENARIOS IN-32. A rerouted task is checked like a task of a project on claude.
func TestRerouteIsCheckedLikeClaudeIN32(t *testing.T) {
	ctx := context.Background()
	cases := append(weakCases(), weakCase{name: "too_wide_and_no_docs",
		text: strings.Replace(readyText, "Docs: update docs/dev/spec/fetch.md.\n", "", 1), paths: []string{fetchDir}})
	for _, tc := range cases {
		for _, strict := range []bool{false, true} {
			for _, accept := range []bool{false, true} {
				t.Run(fmt.Sprintf("IN-32_%s_strict_%v_accept_%v", tc.name, strict, accept), func(t *testing.T) {
					var edit func(*config.Config)
					if strict {
						edit = strictIntake
					}
					r := thinReq(tc.text, tc.paths...)
					r.AcceptWarnings = accept
					want, got := rerouteOutcome(ctx, t, kindClaude, edit, r), rerouteOutcome(ctx, t, kindWeak, edit, r)
					if diff := cmp.Diff(want, got); diff != "" {
						t.Errorf("rerouted (-claude project +weak project):\n%s", diff)
					}
				})
			}
		}
	}
}

type outcome struct {
	Add, Lint, Kind string
	Codes           []string
	Strict, Queues  bool
}

// rerouteOutcome is what intake answers r in a project on projectKind, without what only a weak kind adds.
func rerouteOutcome(ctx context.Context, t *testing.T, projectKind string, edit func(*config.Config),
	r TaskRequest) outcome {
	t.Helper()
	svc, st := weakService(t, projectKind, edit)
	shared := func(ws []model.IntakeWarning) []string {
		return append([]string(nil), slices.DeleteFunc(thinCodes(ws), func(c string) bool {
			return c == WarnRerouted || slices.Contains(weakCodes, c)
		})...)
	}
	text := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	checked, err := svc.Check(ctx, r)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	out := outcome{Lint: text(svc.Lint(ctx, r)), Strict: checked.Strict, Queues: checked.Refusal(false) == nil}
	got, err := svc.Enqueue(ctx, r)
	out.Add = text(err)
	if err != nil {
		if ts := openTasks(t, st); len(ts) != 0 {
			t.Errorf("tasks = %v; want none", ts)
		}
		return out
	}
	stored, err := st.Task(ctx, got.ID)
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	out.Kind, out.Codes = stored.WorkerKind, shared(stored.Warnings)
	if out.Kind == "" {
		out.Kind = projectKind
	}
	wantNotice := projectKind == kindWeak && len(stored.Warnings) > 0
	if slices.Contains(thinCodes(stored.Warnings), WarnRerouted) != wantNotice || !IsNotice(WarnRerouted) {
		t.Errorf("warnings = %v; want the reroute notice: %v", stored.Warnings, wantNotice)
	}
	return out
}

// see SCENARIOS MC-20, IN-32. Every project model setting holds on claude, rerouted or named.
func TestModelSettingsOnClaudeMC20(t *testing.T) {
	ctx := context.Background()
	const label = "risky"
	settings := []struct {
		name string
		rule string
		set  func(p *config.Project, alias string)
	}{
		{"path", "path:internal/**", func(p *config.Project, a string) {
			p.ModelRules.Paths = []config.PathRule{{Glob: "internal/**", Model: a}}
		}},
		{"label", "label:" + label, func(p *config.Project, a string) {
			p.ModelRules.Labels = []config.LabelRule{{Label: label, Model: a}}
		}},
		{"shape", "shape:pr", func(p *config.Project, a string) {
			p.ModelRules.Shapes = map[string]string{string(model.ShapePR): a}
		}},
		{"worker_model", config.RuleWorkerModel, func(p *config.Project, a string) { p.WorkerModel = a }},
		{"model", config.RuleProject, func(p *config.Project, a string) { p.Model = a }},
		{"upgrade", config.RuleFlag, func(p *config.Project, a string) { p.ModelRules.Upgrade = a }},
	}
	for _, setting := range settings {
		for _, alias := range []string{modelOpus, aliasSmall} {
			has := alias == modelOpus
			for _, named := range []string{"", config.DefaultWorkerKind} {
				way := "rerouted"
				if named != "" {
					way = "named"
				}
				t.Run(fmt.Sprintf("MC-20_%s_%s_%s", setting.name, alias, way), func(t *testing.T) {
					svc, st := weakService(t, kindWeak, func(c *config.Config) { setting.set(&c.Projects[0], alias) })
					// thin for a weak kind only, so a task without a named kind is rerouted
					r := thinReq(readyText, "internal/fetch/**")
					r.Worker, r.Labels, r.Upgrade = named, []string{label}, setting.name == "upgrade"
					got, err := svc.Enqueue(ctx, r)
					if named == "" && !has {
						var thin *ThinError
						if !errors.As(err, &thin) || len(openTasks(t, st)) != 0 {
							t.Fatalf("Enqueue = %v; want a refusal", err)
						}
						for _, part := range []string{WarnRerouteModel, alias, "(rule " + setting.rule + ")"} {
							if !strings.Contains(err.Error(), part) {
								t.Errorf("error %q lacks %q", err, part)
							}
						}
						if strings.Contains(err.Error(), "such as") {
							t.Errorf("error %q suggests a kind that cannot run it", err)
						}
						return
					}
					if err != nil || got.WorkerKind != config.DefaultWorkerKind {
						t.Fatalf("Enqueue = %q, %v; want it on %s", got.WorkerKind, err, config.DefaultWorkerKind)
					}
					on := svc.cfg.Current().Projects[0]
					on.WorkerKind = got.WorkerKind
					choice, err := svc.cfg.Current().ChooseModel(on, config.ModelFacts{Shape: string(got.Shape),
						Upgrade: got.Upgrade, Labels: got.Labels, Paths: got.AllowedPaths})
					if has && (err != nil || choice != config.ModelChoice{Model: alias, Rule: setting.rule}) {
						t.Errorf("ChooseModel = %+v, %v; want %s by %s", choice, err, alias, setting.rule)
					}
					if !has && !errors.Is(err, config.ErrModel) {
						t.Errorf("ChooseModel = %+v, %v; want ErrModel", choice, err)
					}
				})
			}
		}
	}
}
