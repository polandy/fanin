package verifymaintain

import (
	"context"
	"fmt"
	"path"
	"strings"
	"testing/fstest"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

func skillDir(p config.Project) string { return skillsRel + "/" + p.VerifyRun.Skill }

// skillFiles lists the files of p's skill dir on origin/<base>; none means the dir is missing. An unreadable git
// is an error, never "missing".
func (s *Service) skillFiles(ctx context.Context, p config.Project) ([]string, error) {
	ref := originRef + p.Base
	out, err := s.git(ctx, p, "ls-tree", "-r", "--name-only", ref, "--", skillDir(p))
	if err != nil {
		return nil, fmt.Errorf("list %s on %s: %w; fix git in %s (fetch origin)", skillDir(p), ref, err, p.Path)
	}
	return strings.Fields(string(out)), nil
}

// features reads the feature map of p's skill on origin/<base>; nil when the skill has no feature file.
func (s *Service) features(ctx context.Context, p config.Project) ([]featuremap.Feature, error) {
	files, err := s.skillFiles(ctx, p)
	if err != nil {
		return nil, err
	}
	dir, ref := skillDir(p)+"/features", originRef+p.Base
	fsys := fstest.MapFS{}
	for _, f := range files {
		rest, ok := strings.CutPrefix(f, dir+"/")
		if !ok || strings.Contains(rest, "/") || path.Ext(rest) != featureMD {
			continue
		}
		raw, err := s.git(ctx, p, "show", ref+":"+f)
		if err != nil {
			return nil, fmt.Errorf("read %s on %s: %w; fix git in %s (fetch origin)", f, ref, err, p.Path)
		}
		fsys[rest] = &fstest.MapFile{Data: raw}
	}
	if len(fsys) == 0 {
		return nil, nil
	}
	return featuremap.Load(fsys, dir)
}

func (s *Service) git(ctx context.Context, p config.Project, args ...string) ([]byte, error) {
	res, err := s.d.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{"git"}, args...), Dir: p.Path,
		Timeout: runtime.GitTimeout})
	if err != nil {
		return nil, err
	}
	return res.Stdout, nil
}
