package verifyview

import (
	"context"
	"fmt"
	"path"
	"strings"
	"testing/fstest"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const featureExt = ".md"

// loadMap reads the feature files of the skill at ref; files is the ref's file list. A skill without a feature
// file is ErrSkill, like an invalid one.
func (s *Service) loadMap(ctx context.Context, t target, ref string, files []string) ([]featuremap.Feature, error) {
	dir := t.featureDir()
	fsys := fstest.MapFS{}
	for _, f := range files {
		rest, ok := strings.CutPrefix(f, dir+"/")
		if !ok || strings.Contains(rest, "/") || path.Ext(rest) != featureExt {
			continue
		}
		raw, err := s.git(ctx, t, "show", ref+":"+f)
		if err != nil {
			return nil, err
		}
		fsys[rest] = &fstest.MapFile{Data: raw}
	}
	if len(fsys) == 0 {
		return nil, fmt.Errorf("%w: no feature file in %s at %s; add features/<name>.md to the skill or fix verify_run.skill",
			ErrSkill, dir, ref)
	}
	feats, err := featuremap.Load(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("%w at %s: %w", ErrSkill, ref, err)
	}
	return feats, nil
}

// The headings of a feature file's body that the view reads (docs/dev/spec/verify.md, "Read views").
const (
	headingUserPath    = "user path"
	headingGotchas     = "gotchas"
	headingSubFeatures = "sub-features"
	headingPrefix      = "## "
	bulletPrefix       = "- "
)

// bodyParts is what a feature file's body says about the feature.
type bodyParts struct {
	userPath    string
	gotchas     []string
	subFeatures []string
}

// parseBody reads the three `## ` sections of a feature body, matched case-insensitively; a missing section is empty.
func parseBody(body string) bodyParts {
	var out bodyParts
	var section string
	var text []string
	flush := func() {
		switch section {
		case headingUserPath:
			out.userPath = strings.TrimSpace(strings.Join(text, "\n"))
		case headingGotchas:
			out.gotchas = bullets(text)
		case headingSubFeatures:
			out.subFeatures = bullets(text)
		}
		text = nil
	}
	for _, line := range strings.Split(body, "\n") {
		if h, ok := strings.CutPrefix(line, headingPrefix); ok {
			flush()
			section = strings.ToLower(strings.TrimSpace(h))
			continue
		}
		text = append(text, line)
	}
	flush()
	return out
}

func bullets(lines []string) []string {
	out := []string{}
	for _, l := range lines {
		if b, ok := strings.CutPrefix(strings.TrimSpace(l), bulletPrefix); ok && strings.TrimSpace(b) != "" {
			out = append(out, strings.TrimSpace(b))
		}
	}
	return out
}

func wireFeature(f featuremap.Feature, last *wire.VerifyResult) wire.VerifyFeature {
	b := parseBody(f.Body)
	if b.gotchas == nil {
		b.gotchas = []string{}
	}
	if b.subFeatures == nil {
		b.subFeatures = []string{}
	}
	return wire.VerifyFeature{Name: f.Name, File: f.File, Paths: f.Paths, SubFeatures: b.subFeatures,
		UserPath: b.userPath, Gotchas: b.gotchas, Last: last}
}
