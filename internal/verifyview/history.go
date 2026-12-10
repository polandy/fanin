package verifyview

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

// History is the last limit runs that report feature, newest first. A run is a regression when the feature failed
// in it and its next older driven (pass or fail) result is a pass; a skipped result is never a regression and does
// not break the comparison. A limit of 0 is HistoryDefault.
func (s *Service) History(ctx context.Context, project, feature string, limit int) (wire.VerifyHistory, error) {
	t, err := s.target(project)
	if err != nil {
		return wire.VerifyHistory{}, err
	}
	out := wire.VerifyHistory{Project: project, Feature: feature, Runs: []wire.VerifyHistoryRun{}}
	if t.vr == nil {
		out.Message = wire.VerifyNotConfigured
		return out, nil
	}
	out.Configured = true
	if limit <= 0 {
		limit = HistoryDefault
	}
	rows, err := s.d.Reader.VerifyRunsByFeature(ctx, project, feature, maxRuns)
	if err != nil {
		return wire.VerifyHistory{}, fmt.Errorf("verifyview: read the verify runs of %s: %w", project, err)
	}
	if len(rows) == 0 {
		return out, s.checkFeature(ctx, t, feature)
	}
	results := make([]model.FeatureResult, len(rows))
	for i, r := range rows {
		results[i] = r.Features[slices.IndexFunc(r.Features, func(f model.FeatureResult) bool { return f.Name == feature })]
	}
	newestDriven := true
	for i, r := range rows {
		res := results[i]
		reg := res.Verdict == model.FeatureFail && previousDriven(results[i+1:]) == model.FeaturePass
		if res.Verdict != model.FeatureSkipped && newestDriven {
			out.Regression, newestDriven = reg, false
		}
		if len(out.Runs) < limit {
			reasons := res.Reasons
			if reasons == nil {
				reasons = []string{}
			}
			out.Runs = append(out.Runs, wire.VerifyHistoryRun{Run: string(r.RunID), Task: string(r.TaskID), Head: r.Head,
				Verdict: string(res.Verdict), Reasons: reasons, At: r.CreatedAt, Regression: reg})
		}
	}
	return out, nil
}

// previousDriven is the first pass or fail verdict of older, newest first; empty when there is none.
func previousDriven(older []model.FeatureResult) model.FeatureVerdict {
	for _, f := range older {
		if f.Verdict != model.FeatureSkipped {
			return f.Verdict
		}
	}
	return ""
}

// checkFeature is ErrNoFeature unless the base branch's map names feature.
func (s *Service) checkFeature(ctx context.Context, t target, feature string) error {
	sha, err := s.revParse(ctx, t, t.baseRef())
	if err != nil {
		return err
	}
	files, err := s.files(ctx, t, sha, true)
	if err != nil {
		return err
	}
	feats, err := s.loadMap(ctx, t, sha, files)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(feats, func(f featuremap.Feature) bool { return f.Name == feature }) {
		return fmt.Errorf("%w %q in project %s; GET /api/v1/projects/%s/verify lists the features", ErrNoFeature, feature, t.p.Name, t.p.Name)
	}
	return nil
}
