package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	// FeatureMapHeader heads the feature map upkeep part of the evidence (SCENARIOS VF-41).
	FeatureMapHeader = "Feature map upkeep (computed by fanind, verified)"
	// FeatureMapInvalidHeader heads the evidence part on an invalid feature map the PR changes (SCENARIOS VF-67).
	FeatureMapInvalidHeader = "Invalid feature map (computed by fanind, verified)"
	// FeatureMapBlockerPrefix leads the ID of the blocker fanind raises for an invalid feature map the PR changes;
	// a digest of every feature file follows, so an acceptance covers only that one state of the map.
	FeatureMapBlockerPrefix = ledger.OwnPrefix + "feature-map-"
	// featureMapRule is the rule quote of fanind's feature map blocker, so the ledger admits it in any round.
	featureMapRule = "fanind requires a feature map that loads: every feature file of the verify skill passes " +
		"featuremap.Load (SCENARIOS VF-67)"
	featureMapHashLen = 12
	skillsDir         = ".claude/skills"
	featuresDir       = "features"
)

// invalidMap is a feature map on the PR head that does not parse or is invalid while the PR changes its files.
type invalidMap struct {
	dir     string
	changed []string
	err     error
	digest  string
}

// writeFeatureMap adds the features whose paths changed while no feature file of the verify skill did. It adds
// nothing for a project without verify_run. A map that is invalid while the PR changes one of its files is returned
// for fanind's own blocker; an unreadable map, an invalid one the PR does not change, or an unreadable file list
// beside an invalid map is ErrEvidence.
func (r *Reviewer) writeFeatureMap(ctx context.Context, b *strings.Builder, req Request,
	wt string) (*invalidMap, error) {
	if r.cfg.VerifySkill == "" {
		return nil, nil
	}
	dir := path.Join(skillsDir, r.cfg.VerifySkill, featuresDir)
	fsys := os.DirFS(filepath.Join(wt, filepath.FromSlash(dir)))
	features, loadErr := featuremap.Load(fsys, dir)
	if loadErr != nil && !invalidLoad(loadErr) {
		return nil, mapError(req, loadErr)
	}
	files, err := r.forge.Files(ctx, req.Repo, req.Number)
	switch {
	case err != nil && loadErr != nil:
		return nil, fmt.Errorf("%w: project %q feature map: %w; the files of %s#%d, which tell whether the PR "+
			"changed it, cannot be read: %w", ErrEvidence, req.Project, loadErr, req.Repo, req.Number, err)
	case err != nil:
		return nil, fmt.Errorf("review: read the files of %s#%d for the feature map check: %w", req.Repo, req.Number, err)
	case loadErr != nil:
		changed := inDir(files, dir)
		if len(changed) == 0 {
			return nil, mapError(req, loadErr)
		}
		digest, err := FeatureMapDigest(fsys)
		if err != nil {
			return nil, mapError(req, fmt.Errorf("%w (%w)", loadErr, err))
		}
		m := &invalidMap{dir: dir, changed: changed, err: loadErr, digest: digest}
		writeInvalidMap(b, m)
		return m, nil
	}
	touched := featuremap.TouchedWithoutUpdate(files, features)
	if len(touched) == 0 {
		return nil, nil
	}
	fmt.Fprintf(b, "\n## %s\n\nThese features' paths changed in this PR while no file of %s changed:\n", FeatureMapHeader, dir)
	for _, f := range touched {
		fmt.Fprintf(b, "- %s (%s)\n", oneLine(f.Name, TextLimit), f.File)
	}
	b.WriteString("Name them in the verdict comment as a minor finding unless the change is clearly " +
		"internal and leaves what the feature file describes true. Fanind computed this list; do not recompute it.\n")
	return nil, nil
}

// invalidLoad reports whether err is a feature map that was read but does not parse or is invalid.
func invalidLoad(err error) bool {
	return errors.Is(err, featuremap.ErrInvalid) || errors.Is(err, featuremap.ErrDuplicate)
}

func mapError(req Request, err error) error {
	return fmt.Errorf("%w: project %q feature map: %w; fix the skill's features/ on the PR head", ErrEvidence,
		req.Project, err)
}

// inDir returns the files below dir.
func inDir(files []string, dir string) []string {
	var out []string
	for _, f := range files {
		if strings.HasPrefix(f, dir+"/") {
			out = append(out, f)
		}
	}
	return out
}

func writeInvalidMap(b *strings.Builder, m *invalidMap) {
	fmt.Fprintf(b, "\n## %s\n\nThis PR changes %s, and the feature map in %s does not load on the head: %s\n",
		FeatureMapInvalidHeader, oneLine(strings.Join(m.changed, ", "), TextLimit), m.dir, oneLine(m.err.Error(), TextLimit))
	b.WriteString("Name it in the verdict comment as one open must-fix blocker with the id `" + m.blocker().ID +
		"` and the impact `" + string(model.ImpactWrongBehaviour) + "`, and mark the PR not ready: fanind requires a " +
		"valid feature map itself and replaces your entry with its own text. Review the rest of the PR as usual. " +
		"Fanind computed this; do not recompute it.\n")
}

func (m *invalidMap) blocker() model.Blocker {
	return FeatureMapBlocker(m.dir, m.changed, m.err, m.digest)
}

// FeatureMapDigest is the hex SHA-256 of the whole state of a feature map: the name and content of every file in
// fsys, the skill's features/ directory. A file that cannot be read is an error.
func FeatureMapDigest(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		h.Write([]byte(name + "\x00" + strconv.Itoa(len(data)) + "\x00"))
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("review: read the feature map for its digest: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FeatureMapBlocker is fanind's own must-fix blocker for the feature map in dir that failed to load with err while the
// PR changes the files changed. It names the file, the reason and the limit from err. Its ID carries digest, the
// FeatureMapDigest of the map, so an owner's acceptance covers only that state of the map; its rule quote and its
// ledger.OwnPrefix keep it from being demoted, split off or downgraded (SCENARIOS VF-67).
func FeatureMapBlocker(dir string, changed []string, err error, digest string) model.Blocker {
	return model.Blocker{
		ID:      FeatureMapBlockerPrefix + digest[:min(len(digest), featureMapHashLen)],
		Class:   model.BlockerMustFix,
		Impact:  model.ImpactWrongBehaviour,
		Summary: oneLine("the feature map does not load on the PR head: "+err.Error(), TextLimit),
		Evidence: oneLine("fanind loaded "+dir+" on the PR head; this PR changes "+strings.Join(changed, ", "),
			TextLimit),
		Acceptance: "every feature file in " + dir + " loads: frontmatter with only name and paths, a unique name, " +
			"and paths within the limit the summary names",
		Status:    model.BlockerOpen,
		RuleQuote: featureMapRule,
		Fanind:    true,
	}
}
