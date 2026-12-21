package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
)

const (
	featT1    = "feat/t1"
	otherCase = "other"
)

type feedCall struct {
	Project  string
	Base     string
	Branches []string
}

type fakeFeed struct {
	calls []feedCall
	err   error
}

func (f *fakeFeed) Feed(_ context.Context, p config.Project, base string, branches ...string) error {
	f.calls = append(f.calls, feedCall{p.Name, base, branches})
	return f.err
}

func remoteSpecProject() config.Project {
	return config.Project{Name: projAlpha, Path: "/srv/alpha", Host: "build1", Base: baseMain}
}

func TestPrepareTreeFeedsTheBaseFirstOnARemoteHostRH8(t *testing.T) {
	feed, wt := &fakeFeed{}, &fakeWorktrees{}
	s := &Scheduler{d: Deps{Worktrees: wt, BaseFeed: feed}}
	spec := &runtime.RunSpec{Worktree: "/srv/alpha-t1", Branch: featT1}
	if err := s.prepareTree(context.Background(), remoteSpecProject(), spec); err != nil {
		t.Fatalf("prepareTree: %v", err)
	}
	if diff := cmp.Diff([]feedCall{{projAlpha, baseMain, nil}}, feed.calls); diff != "" {
		t.Errorf("feed (-want +got):\n%s", diff)
	}
	if len(wt.prepared()) != 1 {
		t.Errorf("prepared = %v, want one", wt.prepared())
	}
}

func TestPrepareTreeFeedsAdoptedBranchRH8(t *testing.T) {
	feed := &fakeFeed{}
	s := &Scheduler{d: Deps{Worktrees: &fakeWorktrees{}, BaseFeed: feed}}
	spec := &runtime.RunSpec{Worktree: "/srv/alpha-t1", Branch: featT1, Adopt: true}
	if err := s.prepareTree(context.Background(), remoteSpecProject(), spec); err != nil {
		t.Fatalf("prepareTree: %v", err)
	}
	if diff := cmp.Diff([]feedCall{{projAlpha, baseMain, []string{featT1}}}, feed.calls); diff != "" {
		t.Errorf("feed (-want +got):\n%s", diff)
	}
}

func TestPrepareTreeLocalProjectNeverFeedsRH8(t *testing.T) {
	feed, wt := &fakeFeed{}, &fakeWorktrees{}
	s := &Scheduler{d: Deps{Worktrees: wt, BaseFeed: feed}}
	p := remoteSpecProject()
	p.Host = config.HostLocal
	if err := s.prepareTree(context.Background(), p, &runtime.RunSpec{Worktree: "/w", Branch: "b"}); err != nil {
		t.Fatalf("prepareTree: %v", err)
	}
	if len(feed.calls) != 0 || len(wt.prepared()) != 1 {
		t.Errorf("feeds = %v, prepared = %v; want no feed and one prepare", feed.calls, wt.prepared())
	}
}

func TestPrepareTreeFailedFeedPreparesNothingRH10(t *testing.T) {
	for name, feedErr := range map[string]error{
		"unreachable": errors.Join(sshexec.ErrHostUnreachable, errors.New("host build1 down")),
		otherCase:     errors.New("fetch failed"),
	} {
		t.Run(name, func(t *testing.T) {
			wt := &fakeWorktrees{}
			s := &Scheduler{d: Deps{Worktrees: wt, BaseFeed: &fakeFeed{err: feedErr}}}
			err := s.prepareTree(context.Background(), remoteSpecProject(), &runtime.RunSpec{Worktree: "/w", Branch: "b"})
			if !errors.Is(err, feedErr) {
				t.Fatalf("prepareTree = %v, want the feed error", err)
			}
			if !strings.Contains(err.Error(), "build1") {
				t.Errorf("error %q does not name the host", err)
			}
			if len(wt.prepared()) != 0 {
				t.Errorf("prepared = %v, want no worktree", wt.prepared())
			}
		})
	}
}

func TestPrepareTreeRemoteWithoutFeedFailsClosedRH10(t *testing.T) {
	wt := &fakeWorktrees{}
	s := &Scheduler{d: Deps{Worktrees: wt}}
	err := s.prepareTree(context.Background(), remoteSpecProject(), &runtime.RunSpec{Worktree: "/w", Branch: "b"})
	if !errors.Is(err, ErrNoBaseFeed) {
		t.Fatalf("prepareTree = %v, want ErrNoBaseFeed", err)
	}
	if len(wt.prepared()) != 0 {
		t.Errorf("prepared = %v, want none", wt.prepared())
	}
}
