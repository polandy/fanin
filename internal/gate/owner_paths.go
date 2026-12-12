package gate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

// OwnerPathsNeedGo is the last reason of a RED for a PR on an owner path or without a readable owner-path list.
const OwnerPathsNeedGo = "changes fanind's guard code; it needs the owner's go for this PR"

// ownerListComment starts a comment line in the owner-path list.
const ownerListComment = "#"

// ownerPaths turns the green res into a RED with CauseOwner when the PR changes a path the owner-path list on the
// base branch names, or the list itself. A missing or invalid list holds the PR the same way; a forge read that
// fails is an error wrapping ErrUnreadable (SCENARIOS QL-16).
func ownerPaths(ctx context.Context, r Reader, t Target, files []string, res Result) (Result, error) {
	globs, why, err := ownerList(ctx, r, t)
	if err != nil {
		return Result{}, err
	}
	if why == "" {
		matched := scope.Inside(append(globs, t.OwnerPathsFile), files)
		if len(matched) == 0 {
			return res, nil
		}
		why = "changes owner paths: " + strings.Join(matched, ", ")
	}
	out := red(CauseOwner, why, OwnerPathsNeedGo)
	out.Head = res.Head
	return out, nil
}

// ownerList reads the list from the base branch; why is set when the list holds the PR instead of naming globs.
func ownerList(ctx context.Context, r Reader, t Target) (globs []string, why string, err error) {
	where := fmt.Sprintf("owner path list %s", t.OwnerPathsFile)
	fr, ok := r.(forge.FileReader)
	if !ok {
		return nil, fmt.Sprintf("%s: the forge of %s cannot read repo files", where, t.Repo), nil
	}
	body, err := fr.File(ctx, t.Repo, t.Base, t.OwnerPathsFile)
	if errors.Is(err, forge.ErrNotFound) {
		return nil, fmt.Sprintf("%s not found on %s; add it or drop gate.owner_paths_file", where, t.Base), nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s on %s: %w", ErrUnreadable, where, t.Base, err)
	}
	globs, err = ParseOwnerPaths(body)
	if err != nil {
		return nil, fmt.Sprintf("%s on %s %v", where, t.Base, err), nil
	}
	return globs, "", nil
}

// ParseOwnerPaths returns the globs of an owner-path list: one per line, blank lines and # comments skipped. An
// entry allowed_paths would refuse is an error naming its line.
func ParseOwnerPaths(body []byte) ([]string, error) {
	var globs []string
	sc := bufio.NewScanner(bytes.NewReader(body))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ownerListComment) {
			continue
		}
		if err := scope.Validate([]string{line}); err != nil {
			return nil, fmt.Errorf("line %d: %s", n, strings.TrimPrefix(err.Error(), scope.ErrInvalid.Error()+": "))
		}
		globs = append(globs, line)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return globs, nil
}
