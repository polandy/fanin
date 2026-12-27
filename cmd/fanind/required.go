package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// requiredChecksTTL is how long the required checks read from a forge serve a project's gates (SCENARIOS GH-27).
const requiredChecksTTL = 10 * time.Minute

type requiredEntry struct {
	names []string
	at    time.Time
}

// requiredCache holds the required checks of each project and base branch; the zero value is empty.
type requiredCache struct {
	mu      sync.Mutex
	entries map[string]requiredEntry
}

// For returns the forge reader and gate target of PR pr of p.
func (f *forges) For(ctx context.Context, p config.Project, pr int) (gate.Reader, gate.Target, error) {
	client, kind, err := f.res.For(p.Name)
	if err != nil {
		return nil, gate.Target{}, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, gate.Target{}, err
	}
	if f.book != nil && f.book.HasUnposted(p.Name) {
		view, err := f.readForStatuses(ctx, client, repo, pr)
		if err != nil {
			return nil, gate.Target{}, err
		}
		if _, err := postVerify(ctx, client, f.book, p.Name, repo, view); err != nil {
			return nil, gate.Target{}, err
		}
	}
	t := gate.Target{Kind: kind, Repo: repo, Number: pr, Base: p.Base, Now: f.clock.Now(),
		OwnerPathsFile: p.Gate.OwnerPathsFile, SharedPaths: p.ScopeSharedPaths, TimingCheck: true,
		FullChecks: p.Gate.FullChecks}
	if t.Required, err = f.requiredChecks(ctx, client, p, repo); err != nil {
		return nil, gate.Target{}, err
	}
	if t.VerifyRequired, err = verifyRequired(ctx, client, p, repo, pr); err != nil {
		return nil, gate.Target{}, err
	}
	if p.Quality != nil {
		t.GuardPaths = p.Quality.GuardPaths
	}
	if t.Series, err = clash.ParseSeries(p.ClashSeries); err != nil {
		return nil, gate.Target{}, err
	}
	if t.Reserved, err = f.reserved(ctx, p, pr); err != nil {
		return nil, gate.Target{}, err
	}
	if f.learns != nil {
		cause, err := f.learns.PRLearnCause(ctx, p.Name, pr)
		if err != nil {
			return nil, gate.Target{}, fmt.Errorf("read the learn task of %s PR #%d: %w; the gate cannot tell a learn "+
				"PR from another", p.Name, pr, err)
		}
		t.Learned = string(cause)
		if t.LearnPR, err = f.learns.PRLearnLabelled(ctx, p.Name, pr); err != nil {
			return nil, gate.Target{}, fmt.Errorf("read the label of the task of %s PR #%d: %w; the gate cannot tell a "+
				"learn PR from another", p.Name, pr, err)
		}
	}
	if kind == forge.KindGitea {
		t.Mirror = f.mirrors.For(p)
	}
	return client, t, nil
}

// readForStatuses reads the PR whose verify statuses are to be posted; a transient error is read again after each of
// github.MergeRetryDelays on the injected clock, and an exhausted retry says so (SCENARIOS GT-17).
func (f *forges) readForStatuses(ctx context.Context, client forge.Forge, repo string, pr int) (forge.PR, error) {
	for i := 0; ; i++ {
		view, err := client.PR(ctx, repo, pr)
		if err == nil {
			return view, nil
		}
		if !forge.Transient(err) {
			return forge.PR{}, fmt.Errorf("read %s#%d to post its verify statuses: %w", repo, pr, err)
		}
		if i == len(github.MergeRetryDelays) {
			return forge.PR{}, fmt.Errorf("read %s#%d to post its verify statuses, retried %d times: %w", repo, pr, i, err)
		}
		select {
		case <-ctx.Done():
			return forge.PR{}, fmt.Errorf("read %s#%d to post its verify statuses: %w", repo, pr, ctx.Err())
		case <-f.clock.After(github.MergeRetryDelays[i]):
		}
	}
}

// verifyRequired reports whether PR pr changes a file matching p's verify_run.required_for; a project without
// verify_run never needs one, and an unreadable file list is an error, never a "no".
func verifyRequired(ctx context.Context, client forge.Forge, p config.Project, repo string, pr int) (bool, error) {
	if p.VerifyRun == nil {
		return false, nil
	}
	files, err := client.Files(ctx, repo, pr)
	if err != nil {
		return false, fmt.Errorf("read the files of %s PR #%d for verify_run.required_for: %w; the gate cannot tell a PR "+
			"that needs a verify from one that does not", repo, pr, err)
	}
	for _, pat := range p.VerifyRun.RequiredFor {
		if slices.ContainsFunc(files, func(f string) bool { return scope.Match(pat, f) }) {
			return true, nil
		}
	}
	return false, nil
}

// requiredChecks returns the checks p's gate requires: gate.required_checks first, then those the forge's branch
// protection and rulesets require, read at most once per requiredChecksTTL. A forge that cannot list them adds none;
// a read that fails is an error, never an empty list.
func (f *forges) requiredChecks(ctx context.Context, client forge.Forge, p config.Project, repo string) ([]string, error) {
	rc, ok := client.(forge.RequiredChecks)
	if !ok {
		return p.Gate.RequiredChecks, nil
	}
	key := p.Name + "\x00" + repo + "\x00" + p.Base
	now := f.clock.Now()
	f.required.mu.Lock()
	e, hit := f.required.entries[key]
	f.required.mu.Unlock()
	if !hit || now.Sub(e.at) >= requiredChecksTTL {
		names, err := rc.RequiredChecks(ctx, repo, p.Base)
		if err != nil {
			return nil, fmt.Errorf("read the required checks of %s %s: %w; the gate cannot tell a missing required check from a green one",
				repo, p.Base, err)
		}
		e = requiredEntry{names: names, at: now}
		f.required.mu.Lock()
		if f.required.entries == nil {
			f.required.entries = map[string]requiredEntry{}
		}
		f.required.entries[key] = e
		f.required.mu.Unlock()
	}
	out := slices.Clone(p.Gate.RequiredChecks)
	for _, n := range e.names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// prLearnCause reads the red cause of a PR's open learn task, "" for none (store.Store, SCENARIOS LR-8).
type prLearnCause interface {
	PRLearnCause(ctx context.Context, project string, pr int) (model.RedCause, error)
	// PRLearnLabelled reports whether the open task of the PR carries the learn label (LR-24).
	PRLearnLabelled(ctx context.Context, project string, pr int) (bool, error)
}

// prReservations reads the open task of a PR and the series numbers it reserved (store.Store).
type prReservations interface {
	PRReservations(ctx context.Context, project string, pr int) (model.TaskID, map[string][]int, error)
}

// reserved returns the numbers the task of PR pr reserved when p reserves numbers; nil for a project without
// reserve_numbers or a PR of no open task (SCENARIOS CH-53).
func (f *forges) reserved(ctx context.Context, p config.Project, pr int) (*gate.Reserved, error) {
	if !p.ReserveNumbers || f.reservations == nil {
		return nil, nil
	}
	task, numbers, err := f.reservations.PRReservations(ctx, p.Name, pr)
	if err != nil {
		return nil, fmt.Errorf("read the reserved numbers of %s PR #%d: %w; the gate cannot tell a reserved number "+
			"from a taken one", p.Name, pr, err)
	}
	if task == "" {
		return nil, nil
	}
	return &gate.Reserved{Task: string(task), Numbers: numbers}, nil
}
