package intake

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

var (
	// weakCodes are the findings only a weak kind adds.
	weakCodes = []string{WarnTooWide, WarnNoTestTarget}

	// testTarget matches a test file name or a scenario id.
	testTarget = regexp.MustCompile(`\b[A-Z]{2}-R?\d+\b|\w(_test|\.test|\.spec)\.\w+|\btest_\w+\.py\b|` +
		`\btests?/[\w./-]+\.\w+`)
	// testFile is testTarget's file names, for the last segment of a path or glob.
	testFile = regexp.MustCompile(`_test\.[\w*{},]+$|\.(test|spec)\.|^test_.*\.py$`)
	// wholeFiles is a last segment that takes every file, or every file of one type, of its directory.
	wholeFiles = regexp.MustCompile(`^\*+(\.[\w{},]+)?$`)
	testDirs   = []string{"test", "tests", "testdata"}
)

const (
	docsDir  = "docs"
	docsExt  = ".md"
	anyDirs  = "**"
	wildcard = "*"
)

// checkThin runs the thin-task check of an owner task and stores its findings on task; ended are the findings on its
// waits. A weak worker kind takes it strictly, or the task leaves for the default kind (IN-14, IN-31, IN-32).
func (r TaskRequest) checkThin(cfg config.Config, p config.Project, task *model.Task,
	ended []model.IntakeWarning) error {
	thin := r.findings(p.Intake)
	found := append(slices.Clone(thin), ended...)
	// readTree left no tree for a default scope: that is the project's config, not this task's mistake.
	found = append(found, r.tree.pathFindings(r.AllowedPaths)...)
	if kind := cmp.Or(r.Worker, p.WorkerKind); cfg.WorkerKinds[kind].IsWeak() {
		weak := r.weakFindings(p.Intake)
		if len(thin)+len(weak) > 0 {
			found = append(found, weak...)
			stronger := strongerKind(cfg)
			var modelErr error
			if stronger != "" {
				if modelErr = r.defaultKindModel(cfg, p, *task); modelErr != nil {
					stronger = ""
				}
			}
			reroute := r.rerouteTo(cfg, p)
			if reroute && modelErr != nil {
				found = append(found, model.IntakeWarning{Code: WarnRerouteModel, Message: fmt.Sprintf(
					"the task cannot go to %s: %v", config.DefaultWorkerKind, modelErr)})
			}
			if !reroute || modelErr != nil {
				return &ThinError{Warnings: findingsOf(found), Lane: task.Lane, Strict: true, Weak: kind,
					Stronger: stronger}
			}
			task.WorkerKind = config.DefaultWorkerKind
			found = append(found, model.IntakeWarning{Code: WarnRerouted, Message: fmt.Sprintf(
				"the task is not ready for the weak worker kind %s; queued on %s", kind, config.DefaultWorkerKind)})
		}
	}
	if err := refuseThin(found, task.Lane, p.Intake.Strict, r.AcceptWarnings); err != nil {
		return err
	}
	task.Warnings = append(task.Warnings, found...)
	return nil
}

// weakFindings lists what a weak worker kind refuses beyond the thin-task findings (SCENARIOS IN-31).
func (r TaskRequest) weakFindings(ic config.Intake) []model.IntakeWarning {
	var out []model.IntakeWarning
	var production, whole []string
	for _, p := range r.AllowedPaths {
		if isTestOrDocPath(p) {
			continue
		}
		production = append(production, p)
		if isWholePackage(p) {
			whole = append(whole, p)
		}
	}
	var wide []string
	if ic.WeakMaxPaths > 0 && len(production) > ic.WeakMaxPaths {
		wide = append(wide, fmt.Sprintf("%d production paths, more than %d (intake.weak_max_paths)", len(production),
			ic.WeakMaxPaths))
	}
	if len(whole) > 0 {
		wide = append(wide, fmt.Sprintf("%s covers a whole package", strings.Join(whole, ", ")))
	}
	if len(wide) > 0 {
		out = append(out, model.IntakeWarning{Code: WarnTooWide, Message: strings.Join(wide, "; ") +
			"; name the files the task changes"})
	}
	if !testTarget.MatchString(r.Task) {
		out = append(out, model.IntakeWarning{Code: WarnNoTestTarget,
			Message: "the text names no test file or scenario id; name the test to write or extend"})
	}
	return out
}

// isTestOrDocPath reports whether an allowed path holds tests or docs only, so it is no production path.
func isTestOrDocPath(p string) bool {
	segs := strings.Split(strings.TrimSuffix(p, "/"), "/")
	base := segs[len(segs)-1]
	return segs[0] == docsDir || path.Ext(base) == docsExt || testFile.MatchString(base) ||
		slices.ContainsFunc(segs, func(s string) bool { return slices.Contains(testDirs, s) })
}

// isWholePackage reports whether p is a directory, every file of one, or a ** glob with only wildcards after it.
func isWholePackage(p string) bool {
	if strings.HasSuffix(p, "/") {
		return true
	}
	segs := strings.Split(p, "/")
	if len(segs) > 1 && wholeFiles.MatchString(segs[len(segs)-1]) {
		return true
	}
	i := slices.Index(segs, anyDirs)
	return i >= 0 && !slices.ContainsFunc(segs[i+1:], func(s string) bool { return !strings.HasPrefix(s, wildcard) })
}

// strongerKind is the kind a weak refusal suggests; empty when the default kind is missing or weak.
func strongerKind(cfg config.Config) string {
	if k, ok := cfg.WorkerKinds[config.DefaultWorkerKind]; ok && !k.IsWeak() {
		return config.DefaultWorkerKind
	}
	return ""
}

// rerouteTo reports whether a task of p's weak kind can go to the default kind instead: the submitter named neither a
// kind nor a model, and the default kind is another configured kind that is not weak (IN-32).
func (r TaskRequest) rerouteTo(cfg config.Config, p config.Project) bool {
	return r.Worker == "" && r.Model == "" && p.WorkerKind != config.DefaultWorkerKind && strongerKind(cfg) != ""
}

// defaultKindModel is the error a run of task on the default kind would start with: a project model setting or the
// upgrade flag names a model that kind lacks (MC-20).
func (r TaskRequest) defaultKindModel(cfg config.Config, p config.Project, task model.Task) error {
	p.WorkerKind = config.DefaultWorkerKind
	_, err := cfg.ChooseModel(p, config.ModelFacts{Shape: string(task.Shape), Upgrade: r.Upgrade, Labels: r.Labels,
		Paths: task.AllowedPaths})
	return err
}
