package gate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

// OwnerPathsNeedGo is the last reason of a RED for a PR on an owner path or without a readable owner-path list.
const OwnerPathsNeedGo = "changes fanind's guard code; it needs the owner's go for this PR"

// ownerListComment starts a comment line in the owner-path list.
const ownerListComment = "#"

// CheckableSection is the line that starts the checkable part of an owner-path list.
const CheckableSection = config.CheckableSection

// OwnerList is an owner-path list split into the paths only the owner releases and those the second check may.
type OwnerList struct {
	Owner, Checkable []string
}

// OwnerOnly returns all files but CheckableOf; the caller puts the list file itself into Owner.
func (l OwnerList) OwnerOnly(files []string) []string {
	checkable := l.CheckableOf(files)
	return slices.DeleteFunc(slices.Clone(files), func(f string) bool { return slices.Contains(checkable, f) })
}

// CheckableOf returns the files that match Checkable and not Owner.
func (l OwnerList) CheckableOf(files []string) []string {
	owned := scope.Inside(l.Owner, files)
	return slices.DeleteFunc(scope.Inside(l.Checkable, files), func(f string) bool { return slices.Contains(owned, f) })
}

// ownerPaths holds a PR that changes a path the owner-path list on the base branch names, or the list itself; old are
// the paths it moved away. A missing or invalid list holds the PR for the owner alone; a forge read that fails is an
// error wrapping ErrUnreadable (SCENARIOS QL-16).
func ownerPaths(ctx context.Context, r Reader, t Target, files, old []string) (hold, error) {
	list, why, err := ownerList(ctx, r, t)
	if err != nil {
		return hold{}, err
	}
	if why != "" {
		return hold{reasons: []string{why, OwnerPathsNeedGo}, ownerOnly: true}, nil
	}
	list.Owner = append(list.Owner, t.OwnerPathsFile)
	globs := slices.Concat(list.Owner, list.Checkable)
	matched := scope.Inside(globs, slices.Concat(files, old))
	if len(matched) == 0 {
		return hold{}, nil
	}
	return hold{
		reasons:   []string{"changes owner paths: " + strings.Join(matched, ", "), OwnerPathsNeedGo},
		files:     matched,
		ownerOnly: len(list.OwnerOnly(matched)) > 0 || len(scope.Inside(globs, old)) > 0 || ownerOnlyKind(matched),
	}, nil
}

// ownerList reads the list from the base branch; why is set when the list holds the PR instead of naming globs.
func ownerList(ctx context.Context, r Reader, t Target) (list OwnerList, why string, err error) {
	where := fmt.Sprintf("owner path list %s", t.OwnerPathsFile)
	fr, ok := r.(forge.FileReader)
	if !ok {
		return OwnerList{}, fmt.Sprintf("%s: the forge of %s cannot read repo files", where, t.Repo), nil
	}
	body, err := fr.File(ctx, t.Repo, t.Base, t.OwnerPathsFile)
	if errors.Is(err, forge.ErrNotFound) {
		return OwnerList{}, fmt.Sprintf("%s not found on %s; add it or drop gate.owner_paths_file", where, t.Base), nil
	}
	if err != nil {
		return OwnerList{}, "", fmt.Errorf("%w: %s on %s: %w", ErrUnreadable, where, t.Base, err)
	}
	list, err = ParseOwnerList(body)
	if err != nil {
		return OwnerList{}, fmt.Sprintf("%s on %s %v", where, t.Base, err), nil
	}
	return list, "", nil
}

// ParseOwnerPaths returns the globs of both parts of an owner-path list in file order.
func ParseOwnerPaths(body []byte) ([]string, error) {
	l, err := ParseOwnerList(body)
	if err != nil {
		return nil, err
	}
	return slices.Concat(l.Owner, l.Checkable), nil
}

// ParseOwnerList reads an owner-path list: one glob per line, blank lines and # comments skipped, the globs after
// the CheckableSection line checkable. An entry allowed_paths would refuse, another line in square brackets without
// a slash or a second section line is an error naming its line.
func ParseOwnerList(body []byte) (OwnerList, error) {
	var l OwnerList
	part, seen := &l.Owner, false
	sc := bufio.NewScanner(bytes.NewReader(body))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, ownerListComment) {
			continue
		}
		if line == CheckableSection {
			if seen {
				return OwnerList{}, fmt.Errorf("line %d: section %s stands twice; keep one", n, line)
			}
			part, seen = &l.Checkable, true
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.Contains(line, "/") {
			return OwnerList{}, fmt.Errorf("line %d: unknown section %s; the only one is %s", n, line, CheckableSection)
		}
		if err := scope.Validate([]string{line}); err != nil {
			return OwnerList{}, fmt.Errorf("line %d: %s", n, strings.TrimPrefix(err.Error(), scope.ErrInvalid.Error()+": "))
		}
		*part = append(*part, line)
	}
	if err := sc.Err(); err != nil {
		return OwnerList{}, fmt.Errorf("read: %w", err)
	}
	return l, nil
}
