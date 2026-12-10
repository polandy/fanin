// Package skills embeds the Claude skills fanin hands to its runs and provisions them beside a worktree
// (docs/dev/spec/verify.md, "Skill provisioning").
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/atomicfile"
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
	skillsRel = ".claude/skills"
	skillFile = "SKILL.md"
	dirSuffix = "-skills"
	dirPerm   = 0o755
	filePerm  = 0o644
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

// Dir is the skills directory of a worktree: a sibling of it, so no tool that globs the worktree sees the skills.
// It holds .claude/skills/<name>/SKILL.md and goes to claude as --add-dir.
func Dir(worktree string) string {
	return filepath.Clean(worktree) + dirSuffix
}

// Provision writes the named skills under Dir(worktree)/.claude/skills/ and returns Dir(worktree). Nothing is written
// into the worktree. Existing files are replaced atomically.
func Provision(worktree string, names ...string) (string, error) {
	root := Dir(worktree)
	for _, name := range names {
		text, err := Text(name)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %w", ErrProvision, filepath.Join(root, skillsRel, name), err)
		}
		dir := filepath.Join(root, skillsRel, name)
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return "", fmt.Errorf("%w: %s: %w; make %s writable", ErrProvision, dir, err, filepath.Dir(root))
		}
		path := filepath.Join(dir, skillFile)
		if err := atomicfile.Write(path, text, filePerm); err != nil {
			return "", fmt.Errorf("%w: %s: %w", ErrProvision, path, err)
		}
	}
	return root, nil
}
