package doctor

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"
	"testing/fstest"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/verify/featuremap"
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
	d.featureMap(ctx, p, v)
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

// featureMap checks the feature files of the verify skill on the base branch: each must parse and match a file of
// the tree, else the map is stale (VF-44).
func (d *doctor) featureMap(ctx context.Context, p config.Project, v *config.VerifyRun) {
	ref := originRemote + p.Base
	dir := skillsDir + "/" + v.Skill + "/features"
	out, err := d.run(ctx, nil, "git", "-C", p.Path, "ls-tree", "-r", "--name-only", ref)
	if err != nil {
		d.add(CheckFeatureMap, p.Name, fmt.Errorf("list %s: %w", ref, err))
		return
	}
	tree := strings.Fields(string(out))
	fsys := fstest.MapFS{}
	for _, f := range tree {
		if rest, ok := strings.CutPrefix(f, dir+"/"); ok && !strings.Contains(rest, "/") && path.Ext(rest) == ".md" {
			raw, err := d.run(ctx, nil, "git", "-C", p.Path, "show", ref+":"+f)
			if err != nil {
				d.add(CheckFeatureMap, p.Name, fmt.Errorf("read %s on %s: %w", f, ref, err))
				return
			}
			fsys[rest] = &fstest.MapFile{Data: raw}
		}
	}
	if len(fsys) == 0 {
		d.add(CheckFeatureMap, p.Name, fmt.Errorf("no feature file in %s on %s; add features/<name>.md to the skill", dir, ref))
		return
	}
	features, err := featuremap.Load(fsys, dir)
	if err != nil {
		d.add(CheckFeatureMap, p.Name, err)
		return
	}
	var stale []string
	for _, f := range features {
		if !f.CoversAny(tree) {
			stale = append(stale, f.Name)
		}
	}
	if len(stale) > 0 {
		d.warn(CheckFeatureMap, p.Name, fmt.Sprintf("stale feature map: %s match no file on %s; fix their paths or remove the files from %s",
			strings.Join(stale, ", "), ref, dir))
		return
	}
	d.add(CheckFeatureMap, p.Name, nil, fmt.Sprintf("%d features, all match files on %s", len(features), ref))
}
