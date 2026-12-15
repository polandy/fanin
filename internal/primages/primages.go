// Package primages hosts a worker's PR images: fanind pushes them to the PR's assets branch with its own forge
// login and answers their raw URLs, so no worker pushes a branch for them (docs/dev/spec/worker-contract.md, SCENARIOS
// AF-6 to AF-10).
package primages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// BranchPrefix starts every assets branch: assets/pr-<n>-<slug>.
const BranchPrefix = "assets/pr-"

// MaxSlug caps the slug of an assets branch.
const MaxSlug = 60

// fallbackSlug names the assets branch of a run whose branch has no usable slug.
const fallbackSlug = "images"

var (
	// ErrDeps is a Service built without one of its collaborators.
	ErrDeps = errors.New("primages: incomplete deps")
	// ErrNotOwn is a PR whose head is not the run's branch, or a run fanind holds no project for.
	ErrNotOwn = errors.New("primages: PR is not this run's")
	// ErrForge is a forge that could not be read or refused the push; its cause is in the message.
	ErrForge = errors.New("primages: forge failed")
)

// nonSlug is every run of characters an assets branch slug does not keep.
var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Runs checks a run's token (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Forge reads a PR's head branch and pushes assets on a project's forge.
type Forge interface {
	HeadBranch(ctx context.Context, p config.Project, pr int) (string, error)
	// PushAssets is forge.ErrNoAssets when the project's forge hosts no images.
	PushAssets(ctx context.Context, p config.Project, req forge.AssetsRequest) (forge.AssetsResult, error)
}

// Deps are the Service's collaborators; all are required except Log.
type Deps struct {
	Runs   Runs
	Config config.Source
	Forge  Forge
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Service pushes the PR images of runs.
type Service struct{ d Deps }

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Config == nil || d.Forge == nil {
		return nil, fmt.Errorf("%w: set Runs, Config and Forge on primages.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Push checks the run token and the images, checks that the PR's head is the run's branch, and pushes the images
// to the PR's assets branch in one commit (SCENARIOS AF-6, AF-7, AF-8).
func (s *Service) Push(ctx context.Context, id model.RunID, token string, in faninmcp.PRImagesUpload) (faninmcp.PRImagesAnswer, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.PRImagesAnswer{}, err
	}
	if in.PR <= 0 {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: pr %d; give the number of this task's PR", faninmcp.ErrPRImage, in.PR)
	}
	if err := faninmcp.CheckPRImages(in.Images); err != nil {
		return faninmcp.PRImagesAnswer{}, err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: project %q of task %q is not configured", ErrNotOwn,
			task.Project, task.ID)
	}
	head, err := s.d.Forge.HeadBranch(ctx, p, in.PR)
	if err != nil {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: read the head of PR #%d of %s: %w; call fanin_pr_images "+
			"again in a minute", ErrForge, in.PR, p.Name, err)
	}
	if head != run.Branch {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: PR #%d of %s has head %q, this run's branch is %q; give "+
			"the number of the PR you opened from %s", ErrNotOwn, in.PR, p.Name, head, run.Branch, run.Branch)
	}
	branch := Branch(in.PR, run.Branch)
	req := forge.AssetsRequest{Branch: branch, Message: fmt.Sprintf("assets: images of PR #%d (task %s)", in.PR, task.ID)}
	for _, im := range in.Images {
		req.Files = append(req.Files, forge.AssetFile{Name: im.Name, Data: im.Content})
	}
	res, err := s.d.Forge.PushAssets(ctx, p, req)
	if errors.Is(err, forge.ErrNoAssets) {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: %w", faninmcp.ErrPRImage, err)
	}
	if err != nil {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: push %s of %s: %w; call fanin_pr_images again, and report "+
			"blocked env_broken if it keeps failing", ErrForge, branch, p.Name, err)
	}
	if len(res.URLs) != len(in.Images) {
		return faninmcp.PRImagesAnswer{}, fmt.Errorf("%w: push %s of %s answered %d URLs for %d images", ErrForge,
			branch, p.Name, len(res.URLs), len(in.Images))
	}
	out := faninmcp.PRImagesAnswer{Branch: branch, Commit: res.Commit, Images: make([]faninmcp.PRImageURL, len(in.Images))}
	for i, im := range in.Images {
		out.Images[i] = faninmcp.PRImageURL{Name: im.Name, URL: res.URLs[i]}
	}
	s.d.Log.InfoContext(ctx, "primages: images pushed", "task_id", string(task.ID), "run_id", string(id),
		"project", p.Name, "pr", in.PR, "branch", branch, "commit", res.Commit, "images", len(in.Images))
	return out, nil
}

// Branch is the assets branch of PR pr whose head is runBranch: assets/pr-<pr>-<slug>, the slug being the last
// segment of runBranch in lower-case letters, digits and dashes.
func Branch(pr int, runBranch string) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(path.Base(runBranch)), "-"), "-")
	if len(slug) > MaxSlug {
		slug = strings.TrimRight(slug[:MaxSlug], "-")
	}
	if slug == "" {
		slug = fallbackSlug
	}
	return fmt.Sprintf("%s%d-%s", BranchPrefix, pr, slug)
}
