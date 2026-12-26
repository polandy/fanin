package gate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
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
	matched, err := exemptShared(ctx, r, t, scope.Inside(globs, slices.Concat(files, old)))
	if err != nil {
		return hold{}, err
	}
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

// exemptShared drops from matched the exact shared paths whose patch only tightens them (loosen.Ratchet through
// scope.DropTightened). It fails closed: a forge without diffs, a patch that is missing, truncated, binary or of a
// moved, new or deleted file keeps the path (SCENARIOS QL-59).
func exemptShared(ctx context.Context, r Reader, t Target, matched []string) ([]string, error) {
	shared := slices.DeleteFunc(slices.Clone(matched), func(p string) bool {
		return p == t.OwnerPathsFile || !slices.Contains(t.SharedPaths, p)
	})
	pr, ok := r.(forge.Patches)
	fr, readsFiles := r.(forge.FileReader)
	if len(shared) == 0 || !ok || !readsFiles {
		return matched, nil
	}
	patches, err := pr.Patches(ctx, t.Repo, t.Number)
	if err != nil {
		return nil, fmt.Errorf("%w: diff of %s#%d for its shared paths: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	var whole []forge.FilePatch
	for _, p := range shared {
		pt, ok, err := wholePatch(ctx, fr, t, p, patches)
		if err != nil {
			return nil, err
		}
		if ok {
			whole = append(whole, pt)
		}
	}
	return scope.DropTightened(shared, matched, whole), nil
}

// wholePatch returns the one patch of the shared path p when it is complete text of a regular file that is on the
// base branch and stays on the head.
func wholePatch(
	ctx context.Context, fr forge.FileReader, t Target, p string, patches []forge.FilePatch,
) (forge.FilePatch, bool, error) {
	var found []forge.FilePatch
	for _, pt := range patches {
		if pt.Path == p {
			found = append(found, pt)
		}
	}
	if len(found) != 1 || found[0].Irregular || found[0].ModeUnknown || !intactHunks(found[0].Patch) ||
		!valueEdits(found[0].Patch) {
		return forge.FilePatch{}, false, nil
	}
	_, err := fr.File(ctx, t.Repo, t.Base, p)
	if errors.Is(err, forge.ErrNotFound) {
		return forge.FilePatch{}, false, nil
	}
	if err != nil {
		return forge.FilePatch{}, false, fmt.Errorf("%w: shared path %s on %s: %w", ErrUnreadable, p, t.Base, err)
	}
	return found[0], true, nil
}

// valueLine is a JSON line whose value is a bare number: its key part and trailing comma, and the number.
var valueLine = regexp.MustCompile(`^(\s*"[^"]*"\s*:\s*)-?\d+(?:\.\d+)?(,?)\s*$`)

// valueEdits reports whether every added line of patch swaps the number of a removed value line with the same key in
// its hunk, so a number in an ID or a key is never read as a limit; a patch of removals alone passes (SCENARIOS QL-59).
func valueEdits(patch string) bool {
	var removed []string
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, hunkStart):
			removed = nil
		case strings.HasPrefix(line, "-"):
			if m := valueLine.FindStringSubmatch(line[1:]); m != nil {
				removed = append(removed, m[1]+m[2])
			}
		case strings.HasPrefix(line, "+"):
			m := valueLine.FindStringSubmatch(line[1:])
			i := -1
			if m != nil {
				i = slices.Index(removed, m[1]+m[2])
			}
			if i < 0 {
				return false
			}
			removed = slices.Delete(removed, i, i+1)
		}
	}
	return true
}

// The marks of a unified diff hunk.
const (
	hunkStart = "@@ -"
	hunkEnd   = " @@"
	noNewline = "\\"
)

// intactHunks reports whether patch is hunks whose lines match their header counts, none of a new or deleted file
// (a range that starts at line 0).
func intactHunks(patch string) bool {
	oldLeft, newLeft, hunks := 0, 0, 0
	for line := range strings.Lines(patch) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, hunkStart):
			r, ok := hunkRanges(line)
			if !ok || oldLeft != 0 || newLeft != 0 || r[0] == 0 || r[2] == 0 {
				return false
			}
			oldLeft, newLeft = r[1], r[3]
			hunks++
		case strings.HasPrefix(line, noNewline) && hunks > 0:
		case strings.HasPrefix(line, "-") && oldLeft > 0:
			oldLeft--
		case strings.HasPrefix(line, "+") && newLeft > 0:
			newLeft--
		case strings.HasPrefix(line, " ") && oldLeft > 0 && newLeft > 0:
			oldLeft--
			newLeft--
		default:
			return false
		}
	}
	return hunks > 0 && oldLeft == 0 && newLeft == 0
}

// hunkRanges parses "@@ -a,b +c,d @@" into a, b, c, d; a missing count is 1.
func hunkRanges(line string) ([4]int, bool) {
	var out [4]int
	ranges, _, ok := strings.Cut(strings.TrimPrefix(line, hunkStart), hunkEnd)
	oldR, newR, split := strings.Cut(ranges, " +")
	if !ok || !split {
		return out, false
	}
	for i, rg := range []string{oldR, newR} {
		start, count, hasCount := strings.Cut(rg, ",")
		if !hasCount {
			count = "1"
		}
		a, errA := strconv.Atoi(start)
		b, errB := strconv.Atoi(count)
		if errA != nil || errB != nil || a < 0 || b < 0 {
			return out, false
		}
		out[2*i], out[2*i+1] = a, b
	}
	return out, true
}
