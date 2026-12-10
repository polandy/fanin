package verify

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// baseSHA resolves the fetched head of the base branch for the run's record.
func (v *Verifier) baseSHA(ctx context.Context, dir, branch string) (string, error) {
	argv := []string{gitProgram, "-C", dir, "rev-parse", "--verify", remote + "/" + branch}
	out, err := v.runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitLimit(argv[3:]...)})
	if err != nil {
		return "", fmt.Errorf("verify: %s: %w", strings.Join(argv, " "), err)
	}
	return strings.TrimSpace(string(out.Stdout)), nil
}

// finish stores the run's record, then posts its status; a run that cannot store its record posts nothing.
func (v *Verifier) finish(ctx context.Context, req Request, pr forge.PR, res Result, evidence string,
	state forge.StatusState, desc string) error {
	if err := v.record(ctx, req, pr, res, evidence); err != nil {
		return err
	}
	return v.post(ctx, req, pr, state, desc)
}

// record writes the verify_runs row of a run; evidence is empty for a head that needed no run.
func (v *Verifier) record(ctx context.Context, req Request, pr forge.PR, res Result, evidence string) error {
	row := model.VerifyRun{Project: req.Project, TaskID: req.TaskID, RunID: req.RunID, PR: req.Number, Head: pr.HeadSHA,
		BaseSHA: res.BaseSHA, Verdict: res.Verdict, Features: res.FeatureResults, EvidenceDir: evidence}
	if err := v.events.RecordVerifyRun(ctx, row); err != nil {
		return fmt.Errorf("verify: record the run of %s#%d: %w", req.Repo, req.Number, err)
	}
	return nil
}
