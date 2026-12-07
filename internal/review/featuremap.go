package review

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	// FeatureMapHeader heads the feature map upkeep part of the evidence (SCENARIOS VF-41).
	FeatureMapHeader = "Feature map upkeep (computed by fanind, verified)"
	skillsDir        = ".claude/skills"
	featuresDir      = "features"
)

// writeFeatureMap adds the features whose paths changed while no feature file of the verify skill did. It adds
// nothing for a project without verify_run; a feature map or file list that cannot be read is ErrEvidence.
func (r *Reviewer) writeFeatureMap(ctx context.Context, b *strings.Builder, req Request, wt string) error {
	if r.cfg.VerifySkill == "" {
		return nil
	}
	dir := path.Join(skillsDir, r.cfg.VerifySkill, featuresDir)
	features, err := featuremap.Load(os.DirFS(filepath.Join(wt, filepath.FromSlash(dir))), dir)
	if err != nil {
		return fmt.Errorf("%w: project %q feature map: %w; fix the skill's features/ on the PR head", ErrEvidence,
			req.Project, err)
	}
	files, err := r.forge.Files(ctx, req.Repo, req.Number)
	if err != nil {
		return fmt.Errorf("review: read the files of %s#%d for the feature map check: %w", req.Repo, req.Number, err)
	}
	touched := featuremap.TouchedWithoutUpdate(files, features)
	if len(touched) == 0 {
		return nil
	}
	fmt.Fprintf(b, "\n## %s\n\nThese features' paths changed in this PR while no file of %s changed:\n", FeatureMapHeader, dir)
	for _, f := range touched {
		fmt.Fprintf(b, "- %s (%s)\n", oneLine(f.Name, TextLimit), f.File)
	}
	b.WriteString("Name them in the verdict comment and mark the PR not ready (a blocker) unless the change is clearly " +
		"internal and leaves what the feature file describes true. Fanind computed this list; do not recompute it.\n")
	return nil
}
