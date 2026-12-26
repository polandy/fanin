package verify

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

// DescriptionFeatureMap is the fanin/verify text of a run that failed on an invalid feature map the PR changes.
const DescriptionFeatureMap = "fail: invalid feature map"

// invalidMap answers a feature map that did not load (SCENARIOS VF-43, VF-64). When it does not parse or is invalid
// and the PR changes a file of it, the run fails with the load error as its reason; anything else stays the error.
func (v *Verifier) invalidMap(ctx context.Context, req Request, pr forge.PR, res Result, dir string,
	loadErr error) (Result, error) {
	loadErr = fmt.Errorf("verify: feature map of skill %q: %w", v.cfg.Skill, loadErr)
	if !errors.Is(loadErr, featuremap.ErrInvalid) && !errors.Is(loadErr, featuremap.ErrDuplicate) {
		return res, loadErr
	}
	files, err := v.forge.Files(ctx, req.Repo, req.Number)
	if err != nil {
		return res, fmt.Errorf("%w; the files of %s#%d, which tell whether the PR changed it, cannot be read: %w",
			loadErr, req.Repo, req.Number, err)
	}
	prefix := filepath.ToSlash(dir) + "/"
	changed := false
	for _, f := range files {
		changed = changed || strings.HasPrefix(f, prefix)
	}
	if !changed {
		return res, loadErr
	}
	res.Verdict, res.Reasons = VerdictFail, []string{loadErr.Error() + "; fix the feature file this PR changes"}
	return res, v.finish(ctx, req, pr, res, "", forge.StatusFailure, DescriptionFeatureMap)
}
