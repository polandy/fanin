package intake

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/scope"
)

// repoTree is what is known of a project's tracked files; unread says why they could not be listed.
type repoTree struct {
	files  []string
	unread string
}

// pathFindings reports each path of r that matches no tracked file or directory and has no existing parent.
func (t *repoTree) pathFindings(paths []string) []model.IntakeWarning {
	if t == nil || len(paths) == 0 {
		return nil
	}
	if t.unread != "" {
		return []model.IntakeWarning{{Code: WarnPathsUnchecked,
			Message: "allowed_paths not checked against the tracked files: " + t.unread}}
	}
	dirs := map[string]bool{}
	for _, f := range t.files {
		for d := path.Dir(f); d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	isDir := func(pattern string) bool {
		for d := range dirs {
			if pathglob.Match(pattern, d) {
				return true
			}
		}
		return false
	}
	var out []model.IntakeWarning
	for _, p := range paths {
		if len(scope.Inside([]string{p}, t.files)) > 0 {
			continue
		}
		bare := strings.TrimSuffix(strings.TrimSuffix(p, "/**"), "/")
		if parent := path.Dir(bare); parent == "." || isDir(bare) || isDir(parent) {
			continue
		}
		out = append(out, model.IntakeWarning{Code: WarnPathMissing, Message: fmt.Sprintf(
			"allowed path %q matches no tracked file and its parent directory does not exist; fix it in allowed_paths (--allow)", p)})
	}
	return out
}

// readTree refuses an allowed_paths entry whose unescaped bracket matches no tracked file (SCENARIOS SC-13) and,
// for a checked task, keeps the tracked files on r for the path check; an unreadable list only skips that check.
func (s *Service) readTree(ctx context.Context, r *TaskRequest) error {
	brackets := slices.ContainsFunc(r.AllowedPaths, func(p string) bool { return strings.ContainsAny(p, "[]") })
	lint := r.Check && strings.TrimSpace(r.Task) != "" && len(r.AllowedPaths) > 0
	if s.tracked == nil || (!brackets && !lint) {
		return nil
	}
	p, ok := s.cfg.Current().Project(r.Project)
	if !ok {
		return nil
	}
	tree := &repoTree{}
	if p.Host != config.HostLocal {
		tree.unread = fmt.Sprintf("project %s runs on host %s", p.Name, p.Host)
	} else {
		files, err := s.tracked(ctx, p)
		switch {
		case err != nil && brackets:
			return fmt.Errorf("intake: list the tracked files of %s to check allowed_paths: %w", r.Project, err)
		case err != nil:
			tree.unread = err.Error()
		case brackets:
			if err := scope.CheckBrackets(r.AllowedPaths, files); err != nil {
				return fmt.Errorf("%w: allowed_paths: %w", ErrInvalid, err)
			}
		}
		tree.files = files
	}
	if lint {
		r.tree = tree
	}
	return nil
}
