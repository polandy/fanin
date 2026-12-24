package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/worktree"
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

// see SCENARIOS RH-8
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

// see SCENARIOS RH-8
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

// see SCENARIOS RH-8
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

// see SCENARIOS CH-81
func TestPrepareTreeFrom(t *testing.T) {
	wt := &fakeWorktrees{}
	s := &Scheduler{d: Deps{Worktrees: wt}}
	p := config.Project{Name: projAlpha, Path: "/srv/alpha", Base: baseMain}
	spec := &runtime.RunSpec{Worktree: "/srv/alpha-t1", Branch: featT1, From: headFirst, FromBranch: "feat/6-pred"}
	if err := s.prepareTree(context.Background(), p, spec); err != nil {
		t.Fatalf("prepareTree: %v", err)
	}
	want := []worktree.Tree{{Path: "/srv/alpha-t1", Branch: featT1, From: headFirst, FromBranch: "feat/6-pred"}}
	if diff := cmp.Diff(want, wt.prepared()); diff != "" {
		t.Errorf("prepared (-want +got):\n%s", diff)
	}
}

// see SCENARIOS RH-10
func TestPrepareTreeFailedFeedPreparesNothingRH10(t *testing.T) {
	for name, feedErr := range map[string]error{
		"unreachable": errors.Join(sshexec.ErrHostUnreachable, errors.New("host build1 down")),
		otherCase:     errors.New("fetch failed"),
	} {
		t.Run(name, func(t *testing.T) {
			wt := &fakeWorktrees{}
			s := &Scheduler{d: Deps{Worktrees: wt, BaseFeed: &fakeFeed{err: feedErr}}}
			err := s.prepareTree(context.Background(), remoteSpecProject(), &runtime.RunSpec{Worktree: "/w", Branch: "b"})
			if unreachable := errors.Is(feedErr, sshexec.ErrHostUnreachable); errors.Is(err, worktree.ErrGit) == unreachable {
				t.Errorf("prepareTree = %v, want ErrGit only for a failure other than an unreachable host", err)
			}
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

// see SCENARIOS RH-10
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

// see SCENARIOS RH-10
func TestSpawnUnreachableHostRetriesRH10(t *testing.T) {
	h := newHarness(t, netConfig())
	h.withOwner()
	h.wt.errs = []error{fmt.Errorf("sched: feed the base: %w", sshexec.ErrHostUnreachable)}
	h.start()
	h.addTask(ownerTask("a1"))
	h.until(func() bool {
		_, ok := h.timers("a1")[TimerSpawnRetry]
		return ok && h.task("a1").State == model.TaskQueued
	})
	if n := h.questionsOf("a1"); n != 0 {
		t.Errorf("open questions = %d, want none", n)
	}
	if got := h.run(RunID("a1", 1)).State; got != model.RunFailed {
		t.Errorf("run = %s, want %s", got, model.RunFailed)
	}
	h.nextSpawnRetry()
	h.until(h.runIn(RunID("a1", 2), model.RunWorking))
}
