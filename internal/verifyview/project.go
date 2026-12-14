package verifyview

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

// Project is the feature map of project on its base branch with each feature's newest result and the coverage
// gaps. A project without verify_run answers Configured false. An unreadable git, skill or store is an error.
func (s *Service) Project(ctx context.Context, project string) (wire.VerifyProject, error) {
	t, err := s.target(project)
	if err != nil {
		return wire.VerifyProject{}, err
	}
	if t.vr == nil {
		return wire.VerifyProject{Project: project, Message: wire.VerifyNotConfigured}, nil
	}
	sha, err := s.revParse(ctx, t, t.baseRef())
	if err != nil {
		return wire.VerifyProject{}, err
	}
	files, err := s.files(ctx, t, sha, true)
	if err != nil {
		return wire.VerifyProject{}, err
	}
	feats, err := s.loadMap(ctx, t, sha, files)
	if err != nil {
		return wire.VerifyProject{}, err
	}
	rows, err := s.d.Reader.VerifyRunsByProject(ctx, project, maxRuns)
	if err != nil {
		return wire.VerifyProject{}, fmt.Errorf("verifyview: read the verify runs of %s: %w", project, err)
	}
	last := lastResults(rows)
	out := wire.VerifyProject{Project: project, Configured: true, Skill: t.vr.Skill, Base: t.p.Base, BaseSHA: sha,
		Features: make([]wire.VerifyFeature, 0, len(feats)),
		Gaps:     &wire.VerifyGaps{NeverVerified: []string{}, Unmapped: []string{}}}
	for _, f := range feats {
		var l *wire.VerifyResult
		if r, ok := last[f.Name]; ok {
			l = &r
		} else {
			out.Gaps.NeverVerified = append(out.Gaps.NeverVerified, f.Name)
		}
		out.Features = append(out.Features, wireFeature(f, l))
	}
	unmapped := featuremap.Unmapped(files, feats)
	out.Gaps.UnmappedTotal = len(unmapped)
	out.Gaps.Unmapped = append(out.Gaps.Unmapped, unmapped[:min(len(unmapped), wire.VerifyUnmappedShown)]...)
	if len(rows) > 0 {
		out.LastRun = runInfo(rows[0])
	}
	return out, nil
}
