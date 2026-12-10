// Package skills embeds the Claude skills fanin hands to its runs and provisions them into a worktree
// (docs/dev/spec/verify.md, "Skill provisioning").
package skills

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/runtime"
)

// The names of the embedded skills.
const (
	// CreateVerify writes a project's verify skill.
	CreateVerify = "create-verify-skill"
	// MaintainVerify keeps a project's verify skill and feature map honest.
	MaintainVerify = "maintain-verify-skill"
	// CreateFormalVerification writes a project's formal-verify skill for one area.
	CreateFormalVerification = "create-formal-verification-skill"
)

const (
	skillsRel  = ".claude/skills"
	skillFile  = "SKILL.md"
	excludeRel = "info/exclude"
	dirPerm    = 0o755
	filePerm   = 0o644
)

//go:embed create-verify-skill/SKILL.md maintain-verify-skill/SKILL.md create-formal-verification-skill/SKILL.md
var embedded embed.FS

// ErrProvision is matched by every error Provision returns.
var ErrProvision = errors.New("skills: provision failed")

// ErrUnknown is a skill name fanin does not embed.
var ErrUnknown = errors.New("skills: unknown skill")

// Text returns the embedded SKILL.md of the named skill.
func Text(name string) ([]byte, error) {
	if name != CreateVerify && name != MaintainVerify && name != CreateFormalVerification {
		return nil, fmt.Errorf("%w %q; use %q, %q or %q", ErrUnknown, name, CreateVerify, MaintainVerify,
			CreateFormalVerification)
	}
	return fs.ReadFile(embedded, name+"/"+skillFile)
}

// Provision writes the named skills under <worktree>/.claude/skills/ and adds them to the repository's
// info/exclude so they never show in git status or land in a PR. Existing files are replaced atomically.
func Provision(ctx context.Context, r runtime.Runner, worktree string, names ...string) error {
	excl, err := excludePath(ctx, r, worktree)
	if err != nil {
		return err
	}
	for _, name := range names {
		text, err := Text(name)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrProvision, filepath.Join(worktree, skillsRel, name), err)
		}
		dir := filepath.Join(worktree, skillsRel, name)
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return fmt.Errorf("%w: %s: %w; make the worktree writable", ErrProvision, dir, err)
		}
		path := filepath.Join(dir, skillFile)
		if err := atomicfile.Write(path, text, filePerm); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrProvision, path, err)
		}
		if err := exclude(excl, "/"+skillsRel+"/"+name+"/"); err != nil {
			return err
		}
	}
	return nil
}

// excludePath asks git for the exclude file of the worktree's repository (a linked worktree shares the main one).
func excludePath(ctx context.Context, r runtime.Runner, worktree string) (string, error) {
	res, err := r.Run(ctx, runtime.Cmd{
		Argv:    []string{"git", "rev-parse", "--path-format=absolute", "--git-path", excludeRel},
		Dir:     worktree,
		Timeout: runtime.GitTimeout,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %s: git cannot name its exclude file: %w; run it in a git worktree", ErrProvision, worktree, err)
	}
	p := strings.TrimSpace(string(res.Stdout))
	if p == "" {
		return "", fmt.Errorf("%w: %s: git named no exclude file; run it in a git worktree", ErrProvision, worktree)
	}
	return p, nil
}

// exclude appends pattern to the exclude file unless a line already holds it.
func exclude(path, pattern string) error {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s: %w", ErrProvision, path, err)
	}
	for _, line := range strings.Split(string(old), "\n") {
		if line == pattern {
			return nil
		}
	}
	data := string(old)
	if data != "" && !strings.HasSuffix(data, "\n") {
		data += "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrProvision, path, err)
	}
	if err := atomicfile.Write(path, []byte(data+pattern+"\n"), filePerm); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrProvision, path, err)
	}
	return nil
}
