package doctor

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// skillsDir is where a project keeps its skills, relative to the checkout.
const skillsDir = ".claude/skills"

// originRemote prefixes the base branch to name the ref the skill must exist on.
const originRemote = "origin/"

// verifyRun checks a project's verify_run: its host is local with a checkout, and its skill dir is on the base
// branch (VF-5, VF-6). A project without the block gets no row.
func (d *doctor) verifyRun(ctx context.Context, p config.Project) {
	v := p.VerifyRun
	if v == nil {
		return
	}
	d.verifyHost(p, v)
	d.verifySkill(ctx, p, v)
}

func (d *doctor) verifyHost(p config.Project, v *config.VerifyRun) {
	if v.Host != config.HostLocal {
		d.add(CheckVerifyHost, p.Name, fmt.Errorf("verify_run.host is %q, not %s; set host: %s", v.Host, config.HostLocal, config.HostLocal))
		return
	}
	if fi, err := os.Stat(p.Path); err != nil || !fi.IsDir() {
		d.add(CheckVerifyHost, p.Name, fmt.Errorf("checkout %s of verify_run.host %s is not a directory; fix path in the project file", p.Path, v.Host))
		return
	}
	d.add(CheckVerifyHost, p.Name, nil, v.Host+", checkout "+p.Path)
}

func (d *doctor) verifySkill(ctx context.Context, p config.Project, v *config.VerifyRun) {
	rel := skillsDir + "/" + v.Skill
	ref := originRemote + p.Base
	out, err := d.run(ctx, nil, "git", "-C", p.Path, "ls-tree", "--name-only", ref, "--", rel)
	switch {
	case err != nil:
		d.add(CheckVerifySkill, p.Name, fmt.Errorf("read %s on %s: %w", rel, ref, err))
	case strings.TrimSpace(string(out)) == "":
		d.add(CheckVerifySkill, p.Name, fmt.Errorf("skill %q: no %s on %s; merge the skill into %s first or fix verify_run.skill",
			v.Skill, rel, ref, p.Base))
	default:
		d.add(CheckVerifySkill, p.Name, nil, rel+" on "+ref)
	}
}
