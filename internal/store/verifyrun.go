package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/polandy/fanin/internal/model"
)

const verifyRunCols = `id, project, task_id, run_id, pr, head, base_sha, verdict, features, evidence_dir, created_at`

// RecordVerifyRun stores one verify run, stamped with the store's clock (SCENARIOS VU-4). The row is a record of the
// run; nothing derives the feature map from it.
func (s *Store) RecordVerifyRun(ctx context.Context, r model.VerifyRun) error {
	if r.Project == "" || r.RunID == "" || r.Head == "" || !r.Verdict.Valid() {
		return fmt.Errorf("%w: verify run has project %q, run %q, head %q, verdict %q; set the first three and use pass, fail or skill_broken",
			ErrInvalid, r.Project, r.RunID, r.Head, r.Verdict)
	}
	for _, f := range r.Features {
		if f.Name == "" || !f.Verdict.Valid() {
			return fmt.Errorf("%w: verify run %s has feature %q with verdict %q; name it and use pass, fail or skipped",
				ErrInvalid, r.RunID, f.Name, f.Verdict)
		}
	}
	feats, err := json.Marshal(append([]model.FeatureResult{}, r.Features...))
	if err != nil {
		return fmt.Errorf("store: encode the features of verify run %s: %w", r.RunID, err)
	}
	_, err = s.exec(ctx, "RecordVerifyRun", `INSERT INTO verify_runs (`+verifyRunCols[len("id, "):]+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Project, string(r.TaskID), string(r.RunID), r.PR, r.Head, r.BaseSHA,
		string(r.Verdict), string(feats), r.EvidenceDir, toDB(s.clock.Now()))
	if err != nil {
		return fmt.Errorf("store: record verify run %s of %s: %w", r.RunID, r.Project, err)
	}
	return nil
}

// VerifyRunsByProject returns the newest verify runs of a project, at most limit (capped at model.VerifyRunsMax).
func (s *Store) VerifyRunsByProject(ctx context.Context, project string, limit int) ([]model.VerifyRun, error) {
	return s.verifyRuns(ctx, limit, `project = ?`, project)
}

// VerifyRunsByTask returns the newest verify runs of a task, at most limit (capped at model.VerifyRunsMax).
func (s *Store) VerifyRunsByTask(ctx context.Context, task model.TaskID, limit int) ([]model.VerifyRun, error) {
	return s.verifyRuns(ctx, limit, `task_id = ?`, string(task))
}

// VerifyRunsByFeature returns the newest verify runs of a project that report feature, at most limit (capped at
// model.VerifyRunsMax).
func (s *Store) VerifyRunsByFeature(ctx context.Context, project, feature string, limit int) ([]model.VerifyRun, error) {
	if feature == "" {
		return nil, fmt.Errorf("%w: verify runs by feature need a feature name", ErrInvalid)
	}
	return s.verifyRuns(ctx, limit, `project = ? AND EXISTS (SELECT 1 FROM json_each(features)
		WHERE json_extract(value, '$.name') = ?)`, project, feature)
}

// VerifyRunsByRun returns the rows of one run, newest first, at most limit (capped at model.VerifyRunsMax); a run has
// one row per verify attempt.
func (s *Store) VerifyRunsByRun(ctx context.Context, run model.RunID, limit int) ([]model.VerifyRun, error) {
	if run == "" {
		return nil, fmt.Errorf("%w: verify runs by run need a run id", ErrInvalid)
	}
	return s.verifyRuns(ctx, limit, `run_id = ?`, string(run))
}

func (s *Store) verifyRuns(ctx context.Context, limit int, where string, args ...any) ([]model.VerifyRun, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: verify run limit is %d; ask for at least 1", ErrInvalid, limit)
	}
	limit = min(limit, model.VerifyRunsMax)
	rows, err := s.db.QueryContext(ctx, `SELECT `+verifyRunCols+` FROM verify_runs WHERE `+where+
		` ORDER BY created_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: read verify runs: %w", err)
	}
	return scanAll(rows, func(sc scanner) (model.VerifyRun, error) {
		var r model.VerifyRun
		var task, run, verdict, feats string
		var at int64
		if err := sc.Scan(&r.ID, &r.Project, &task, &run, &r.PR, &r.Head, &r.BaseSHA, &verdict, &feats, &r.EvidenceDir,
			&at); err != nil {
			return r, err
		}
		if err := json.Unmarshal([]byte(feats), &r.Features); err != nil {
			return r, fmt.Errorf("decode the features of verify run %s: %w", run, err)
		}
		r.TaskID, r.RunID, r.Verdict, r.CreatedAt = model.TaskID(task), model.RunID(run), model.VerifyVerdict(verdict), fromDB(at)
		if len(r.Features) == 0 {
			r.Features = nil
		}
		if r.EvidenceDir != "" {
			_, serr := os.Stat(r.EvidenceDir)
			r.EvidenceGone = os.IsNotExist(serr)
		}
		return r, nil
	})
}
