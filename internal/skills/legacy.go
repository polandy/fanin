package skills

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/runtime"
)

// ErrLegacy is matched by every error RemoveLegacy returns.
var ErrLegacy = errors.New("skills: legacy cleanup failed")

const (
	gitProgram  = "git"
	excludePath = "info/exclude"
)

// embeddedNames are the names of every embedded skill.
var embeddedNames = []string{CreateVerify, MaintainVerify, CreateFormalVerification}

// RemoveLegacy removes the copies of fanin's skills that older versions wrote into worktree/.claude/skills/ and the
// matching lines of the repository's info/exclude. A copy goes only when git does not track it and its SKILL.md is the
// embedded text; a tracked or edited one is kept and logged, with its exclude line (docs/dev/spec/verify.md, "Legacy
// copies").
func RemoveLegacy(ctx context.Context, r runtime.Runner, log *slog.Logger, worktree string) error {
	drop := map[string]bool{}
	for _, name := range embeddedNames {
		keep, err := legacyKept(ctx, r, log, worktree, name)
		if err != nil {
			return err
		}
		if !keep.untracked {
			drop[excludeLine(name)] = true
		}
	}
	return dropExclude(ctx, r, worktree, drop)
}

// kept says whether a skill's copy stays and, if so, is untracked (its exclude line is then still needed).
type kept struct{ untracked bool }

// legacyKept removes name's copy when it is fanin's own and untracked, and reports an untracked copy it keeps.
func legacyKept(ctx context.Context, r runtime.Runner, log *slog.Logger, worktree, name string) (kept, error) {
	rel := filepath.Join(skillsRel, name)
	dir := filepath.Join(worktree, rel)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return kept{}, nil
	} else if err != nil {
		return kept{}, fmt.Errorf("%w: %s: %w", ErrLegacy, dir, err)
	}
	res, err := git(ctx, r, worktree, "ls-files", "--", rel)
	if err != nil {
		return kept{}, err
	}
	if strings.TrimSpace(string(res)) != "" {
		log.WarnContext(ctx, "skills: keeping a tracked skill of the same name as fanin's", "skill", name, "path", dir)
		return kept{}, nil
	}
	want, err := Text(name)
	if err != nil {
		return kept{}, fmt.Errorf("%w: %s: %w", ErrLegacy, dir, err)
	}
	if !ownCopy(dir, want) {
		log.WarnContext(ctx, "skills: keeping an edited skill of the same name as fanin's; remove it by hand if it is "+
			"a legacy copy", "skill", name, "path", dir)
		return kept{untracked: true}, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return kept{}, fmt.Errorf("%w: %s: %w; remove it by hand", ErrLegacy, dir, err)
	}
	log.InfoContext(ctx, "skills: removed a legacy skill copy from the worktree", "skill", name, "path", dir)
	return kept{}, nil
}

// ownCopy reports whether dir holds exactly SKILL.md with the embedded text.
func ownCopy(dir string, want []byte) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != skillFile {
		return false
	}
	got, err := os.ReadFile(filepath.Join(dir, skillFile))
	return err == nil && bytes.Equal(got, want)
}

func excludeLine(name string) string { return "/" + filepath.ToSlash(skillsRel) + "/" + name + "/" }

// dropExclude removes the drop lines from the repository's info/exclude; a missing file or no match writes nothing.
func dropExclude(ctx context.Context, r runtime.Runner, worktree string, drop map[string]bool) error {
	out, err := git(ctx, r, worktree, "rev-parse", "--git-path", excludePath)
	if err != nil {
		return err
	}
	path := strings.TrimSpace(string(out))
	if !filepath.IsAbs(path) {
		path = filepath.Join(worktree, path)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrLegacy, path, err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	var keep []string
	for _, l := range lines {
		if !drop[strings.TrimSpace(l)] {
			keep = append(keep, l)
		}
	}
	if len(keep) == len(lines) {
		return nil
	}
	if err := atomicfile.Write(path, []byte(strings.Join(keep, "")), filePerm); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrLegacy, path, err)
	}
	return nil
}

// git runs git in dir and returns its stdout.
func git(ctx context.Context, r runtime.Runner, dir string, args ...string) ([]byte, error) {
	argv := append([]string{gitProgram, "-C", dir}, args...)
	res, err := r.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return nil, fmt.Errorf("%w: git %s: %w", ErrLegacy, strings.Join(args, " "), err)
	}
	return res.Stdout, nil
}
