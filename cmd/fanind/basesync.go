package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// errOriginMoved is a project whose origin named more than one repo since fanind started.
var errOriginMoved = errors.New("the project's origin changed since fanind started")

// seenRepos remembers per project the first repo its origin named and any other one it named later.
type seenRepos struct {
	mu           sync.Mutex
	first, other map[string]string
}

// note records that project's origin names repo.
func (s *seenRepos) note(project, repo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.first == nil {
		s.first, s.other = map[string]string{}, map[string]string{}
	}
	if s.first[project] == "" {
		s.first[project] = repo
	} else if s.first[project] != repo {
		s.other[project] = repo
	}
}

// steady is errOriginMoved when project's origin named two repos.
func (s *seenRepos) steady(project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if other := s.other[project]; other != "" {
		return fmt.Errorf("%w: %s named %s and %s; check origin and restart fanind", errOriginMoved, project,
			s.first[project], other)
	}
	return nil
}

// OnBase reports whether the forge's base branch of p holds commit. A worker can rewrite the checkout's origin, so an
// origin that ever named another repo gives no answer (SCENARIOS MG-43).
func (f *forges) OnBase(ctx context.Context, p config.Project, commit string) (bool, error) {
	bs, repo, err := f.baseSync(ctx, p)
	if err != nil {
		return false, err
	}
	if err := f.origins.steady(p.Name); err != nil {
		return false, err
	}
	diff, err := bs.BaseAhead(ctx, repo, commit, p.Base)
	if err != nil {
		return false, err
	}
	return diff.Commits == 0, nil
}

// baseSync is p's forge client as a forge.BaseSync, with p's repo.
func (f *forges) baseSync(ctx context.Context, p config.Project) (forge.BaseSync, string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, "", err
	}
	bs, ok := client.(forge.BaseSync)
	if !ok {
		return nil, "", fmt.Errorf("%w: the forge of %s cannot compare a head with its base", forge.ErrInvalidRequest,
			p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, "", err
	}
	return bs, repo, nil
}

// Behind counts the commits of p's base that head of PR pr lacks (SCENARIOS MG-29).
func (f *forges) Behind(ctx context.Context, p config.Project, _ int, head string) (int, error) {
	bs, repo, err := f.baseSync(ctx, p)
	if err != nil {
		return 0, err
	}
	diff, err := bs.BaseAhead(ctx, repo, p.Base, head)
	if err != nil {
		return 0, err
	}
	return diff.Commits, nil
}

// UpdateBranch merges p's base into the branch of PR pr and returns the merge commit, "" when the forge names none
// (SCENARIOS MG-29, MG-43).
func (f *forges) UpdateBranch(ctx context.Context, p config.Project, pr int, head string) (string, error) {
	bs, repo, err := f.baseSync(ctx, p)
	if err != nil {
		return "", err
	}
	return bs.UpdateBranch(ctx, repo, pr, head)
}

// repo reads owner/name from the origin of p's checkout, or of its mirror for a remote project (RH-8).
func (f *forges) repo(ctx context.Context, p config.Project) (string, error) {
	dir, err := f.originDir(p)
	if err != nil {
		return "", err
	}
	argv := []string{gitProgram, "-C", dir, "remote", "get-url", "origin"}
	res, err := f.runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitTimeout})
	if err != nil {
		return "", fmt.Errorf("read the origin of %s at %s: %w; set origin to the forge URL", p.Name, dir, err)
	}
	repo, err := doctor.ParseRepo(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return "", fmt.Errorf("origin of %s at %s: %w", p.Name, dir, err)
	}
	f.origins.note(p.Name, repo)
	return repo, nil
}
