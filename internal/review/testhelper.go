package review

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
)

const (
	goExt      = ".go"
	goModFile  = "go.mod"
	pkgClause  = "package "
	modClause  = "module "
	testSuffix = "test"
	utilSuffix = "testutil"
)

// markHelpers returns commits with the source files of test-only helper packages marked (SCENARIOS OC-70).
func (r *Reviewer) markHelpers(ctx context.Context, dir string, commits []commit) ([]commit, error) {
	out := slices.Clone(commits)
	for i := range out {
		helpers, err := r.helperFiles(ctx, dir, out[i])
		if err != nil {
			return nil, err
		}
		out[i].helpers = helpers
	}
	return out, nil
}

// helperFiles are the files of c that belong to a test-only helper package at c.
func (r *Reviewer) helperFiles(ctx context.Context, dir string, c commit) (map[string]bool, error) {
	helpers, seen := map[string]bool{}, map[string]bool{}
	for _, f := range c.files {
		if path.Ext(f) != goExt || kindOf(f) != kindSource {
			continue
		}
		pkg := path.Dir(f)
		helper, ok := seen[pkg]
		if !ok {
			var err error
			if helper, err = r.isTestHelper(ctx, dir, c.sha, pkg); err != nil {
				return nil, fmt.Errorf("review: the imports of package %s at %s: %w", pkg, short(c.sha), err)
			}
			seen[pkg] = helper
		}
		if helper {
			helpers[f] = true
		}
	}
	return helpers, nil
}

// isTestHelper reports whether the Go package in pkg at sha is named as test code and no non-test file imports it.
func (r *Reviewer) isTestHelper(ctx context.Context, dir, sha, pkg string) (bool, error) {
	if pkg == "." {
		pkg = ""
	}
	if !testName(path.Base(pkg)) {
		named, err := r.testPackageName(ctx, dir, sha, pkg)
		if err != nil || !named {
			return false, err
		}
	}
	imp, err := r.importPath(ctx, dir, sha, pkg)
	if err != nil {
		return false, err
	}
	_, imported, err := r.grep(ctx, dir, "-q", "-F", "-e", `"`+imp+`"`, "-e", "`"+imp+"`", sha, "--", "*"+goExt,
		":(exclude)*_test.go", ":(exclude)vendor", ":(exclude,glob)**/testdata/**")
	return err == nil && !imported, err
}

func testName(name string) bool {
	return strings.HasSuffix(name, testSuffix) || strings.HasSuffix(name, utilSuffix)
}

// testPackageName reads the package clauses of pkg; a package deleted at sha has none.
func (r *Reviewer) testPackageName(ctx context.Context, dir, sha, pkg string) (bool, error) {
	prefix := ""
	if pkg != "" {
		prefix = pkg + "/"
	}
	out, _, err := r.grep(ctx, dir, "-h", "-E", "-e", "^package[[:space:]]", sha, "--", ":(glob)"+prefix+"*"+goExt,
		":(exclude,glob)"+prefix+"*_test.go")
	if err != nil {
		return false, err
	}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(strings.TrimPrefix(l, pkgClause)); len(f) > 0 && testName(f[0]) {
			return true, nil
		}
	}
	return false, nil
}

// importPath is the import path of pkg at sha, from the nearest go.mod above it.
func (r *Reviewer) importPath(ctx context.Context, dir, sha, pkg string) (string, error) {
	out, _, err := r.grep(ctx, dir, "-E", "-e", "^module[[:space:]]", sha, "--", ":(glob)**/"+goModFile,
		":(exclude)vendor")
	if err != nil {
		return "", err
	}
	imp, depth := "", -1
	for _, l := range strings.Split(out, "\n") {
		file, clause, ok := strings.Cut(strings.TrimPrefix(l, sha+":"), ":")
		f := strings.Fields(strings.TrimPrefix(clause, modClause))
		if !ok || len(f) == 0 {
			continue
		}
		root := strings.TrimSuffix(strings.TrimSuffix(file, goModFile), "/")
		rel, below := pkg, true
		if root != "" {
			rel, below = strings.CutPrefix(pkg+"/", root+"/")
			rel = strings.TrimSuffix(rel, "/")
		}
		if !below || len(root) <= depth {
			continue
		}
		module := f[0]
		if unquoted, err := strconv.Unquote(module); err == nil {
			module = unquoted
		}
		imp, depth = path.Join(module, rel), len(root)
	}
	if imp == "" {
		return "", fmt.Errorf("%w: no go.mod with a module line above %q; add one", ErrUnreadable, pkg)
	}
	return imp, nil
}

// grep runs git grep on a commit's tree; no match is no error.
func (r *Reviewer) grep(ctx context.Context, dir string, args ...string) (string, bool, error) {
	return r.gitAsk(ctx, dir, append([]string{"grep", "--no-line-number", "--no-column", "--color=never"}, args...)...)
}

// helperVerdict recomputes a broken order with the test-only helper packages as test code; an unreadable import
// graph keeps the strict commits and is logged.
func (r *Reviewer) helperVerdict(ctx context.Context, req Request, commits []commit) ([]commit, error) {
	if v, _ := orderVerdict(commits); v != orderBroken {
		return commits, nil
	}
	marked, err := r.markHelpers(ctx, req.Dir, commits)
	if err == nil {
		return marked, nil
	}
	if ctx.Err() != nil {
		return nil, err
	}
	slog.WarnContext(ctx, "review: the import graph is unreadable; test helper packages count as source",
		"task_id", req.TaskID, "run_id", req.RunID, "project", req.Project, "pr", req.Number, "err", err)
	return commits, nil
}
