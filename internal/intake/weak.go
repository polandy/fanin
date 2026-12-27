package intake

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

var (
	// thinTaskCodes are the findings of the thin-task check, weakCodes those only a weak kind adds.
	thinTaskCodes = []string{WarnNoScope, WarnShortText, WarnNoTests, WarnNoDocs, WarnNoModel}
	weakCodes     = []string{WarnTooWide, WarnNoTestTarget}

	// testTarget matches a test file name or a scenario id.
	testTarget = regexp.MustCompile(`\b[A-Z]{2}-R?\d+\b|\w(_test|\.test|\.spec)\.\w+|\btest_\w+\.py\b|` +
		`\btests?/[\w./-]+\.\w+`)
	testDirs = []string{"test", "tests", "testdata"}
)

const (
	docsDir   = "docs"
	docsExt   = ".md"
	anyDirs   = "**"
	wildcard  = "*"
	goTestEnd = "_test.go"
)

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
	return segs[0] == docsDir || path.Ext(base) == docsExt || strings.HasSuffix(base, goTestEnd) ||
		strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		slices.ContainsFunc(segs, func(s string) bool { return slices.Contains(testDirs, s) })
}

// isWholePackage reports whether p is a ** glob, or a directory, with only wildcards after the ** segment.
func isWholePackage(p string) bool {
	if strings.HasSuffix(p, "/") {
		return true
	}
	segs := strings.Split(p, "/")
	i := slices.Index(segs, anyDirs)
	return i >= 0 && !slices.ContainsFunc(segs[i+1:], func(s string) bool { return !strings.HasPrefix(s, wildcard) })
}

// rerouteTo reports whether a task of p's weak kind can go to the default kind instead: the submitter named neither a
// kind nor a model, and the default kind is another configured kind that is not weak (IN-32).
func (r TaskRequest) rerouteTo(cfg config.Config, p config.Project) bool {
	k, ok := cfg.WorkerKinds[config.DefaultWorkerKind]
	return r.Worker == "" && r.Model == "" && p.WorkerKind != config.DefaultWorkerKind && ok && !k.IsWeak()
}
