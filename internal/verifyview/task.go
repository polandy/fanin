package verifyview

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

// Task is the verify view of a task's newest verify run: the features its diff touched, the ones the run drove,
// the verdict and reasons, and the evidence. A task without a run is never_verified; a project without verify_run
// answers Configured false.
func (s *Service) Task(ctx context.Context, id model.TaskID) (wire.VerifyTask, error) {
	task, err := s.d.Reader.Task(ctx, id)
	if isNotFound(err) {
		return wire.VerifyTask{}, fmt.Errorf("%w %q; GET /api/v1/tasks lists the open ones", ErrNoTask, id)
	}
	if err != nil {
		return wire.VerifyTask{}, fmt.Errorf("verifyview: read task %s: %w", id, err)
	}
	t, err := s.target(task.Project)
	if err != nil {
		return wire.VerifyTask{}, err
	}
	out := wire.VerifyTask{TaskID: string(id), Project: task.Project, Reasons: []string{}, Touched: []string{},
		Driven: []wire.VerifyFeatureResult{}, Evidence: wire.VerifyEvidence{Files: []wire.EvidenceFile{}}}
	if t.vr == nil {
		out.Message = wire.VerifyNotConfigured
		return out, nil
	}
	out.Configured = true
	rows, err := s.d.Reader.VerifyRunsByTask(ctx, id, 1)
	if err != nil {
		return wire.VerifyTask{}, fmt.Errorf("verifyview: read the verify runs of %s: %w", id, err)
	}
	if len(rows) == 0 {
		out.State = wire.VerifyStateNeverVerified
		return out, nil
	}
	row := rows[0]
	out.State, out.Run, out.PR, out.Head, out.BaseSHA, out.At, out.Verdict = wire.VerifyStateVerified, string(row.RunID),
		row.PR, row.Head, row.BaseSHA, row.CreatedAt, string(row.Verdict)
	for _, f := range row.Features {
		reasons := f.Reasons
		if reasons == nil {
			reasons = []string{}
		}
		out.Driven = append(out.Driven, wire.VerifyFeatureResult{Name: f.Name, Verdict: string(f.Verdict), Reasons: reasons})
	}
	if err := s.diffView(ctx, t, row, &out); err != nil {
		return wire.VerifyTask{}, err
	}
	if err := evidenceView(row, &out); err != nil {
		return wire.VerifyTask{}, err
	}
	return out, nil
}

// diffView sets the mode, the map source and the touched features from the run's diff.
func (s *Service) diffView(ctx context.Context, t target, row model.VerifyRun, out *wire.VerifyTask) error {
	base := row.BaseSHA
	if base == "" {
		base = t.baseRef()
	}
	raw, err := s.git(ctx, t, "diff", "--name-only", base+"..."+row.Head)
	if err != nil {
		return err
	}
	files := strings.Fields(string(raw))
	out.MapSource, out.Mode = wire.VerifyMapBase, wire.VerifyModeRun
	for _, f := range files {
		if strings.HasPrefix(f, t.featureDir()+"/") {
			out.MapSource = wire.VerifyMapHead
		}
	}
	switch featuremap.Select(files, nil).Mode {
	case featuremap.Skip:
		out.Mode = wire.VerifyModeDocsOnly
		return nil
	case featuremap.Exempt:
		out.Mode = wire.VerifyModeBootstrap
		return nil
	}
	ref := base
	if out.MapSource == wire.VerifyMapHead {
		ref = row.Head
	}
	tree, err := s.files(ctx, t, ref, false)
	if err != nil {
		return err
	}
	feats, err := s.loadMap(ctx, t, ref, tree)
	if err != nil {
		return err
	}
	for _, f := range featuremap.Select(files, feats).Features {
		out.Touched = append(out.Touched, f.Name)
	}
	return nil
}

// evidenceView sets the reasons and manifest entries from the run's evidence directory; a swept one is flagged.
func evidenceView(row model.VerifyRun, out *wire.VerifyTask) error {
	if row.EvidenceDir == "" {
		return nil
	}
	a, err := ReadAttempt(row.EvidenceDir)
	if errors.Is(err, ErrSwept) {
		out.Evidence.Swept = true
		return nil
	}
	if err != nil {
		return err
	}
	out.Reasons = a.Reasons
	for _, f := range a.Files {
		wf := wire.EvidenceFile{Name: f.Name, Kind: string(f.Kind), Feature: f.Feature, Bytes: f.Bytes, SHA256: f.SHA256}
		if ct, ok := ContentType(f.Kind, f.Name); ok {
			wf.ContentType, wf.URL = ct, EvidenceURL(string(row.RunID), f.Name, row.EvidenceDir)
		}
		out.Evidence.Files = append(out.Evidence.Files, wf)
	}
	return nil
}
