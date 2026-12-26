package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/sched"
)

// TestRH26TheMergeCleanupDeletesTheMirrorRef covers SCENARIOS RH-26: the merged branch's ref goes from the mirror of the
// task's host, and a local task has none.
func TestRH26TheMergeCleanupDeletesTheMirrorRef(t *testing.T) {
	r := newTHRig(t)
	wired := r.fg.trees.(hostGit)
	for id, want := range map[model.TaskID]bool{thTask1: true, thTask2: true, thTask3: false} {
		t.Run("RH-26_"+string(id), func(t *testing.T) {
			git, p := &recordedGit{}, sched.OnTaskHost(r.p, r.tasks[id])
			c := hostCleaner{git: hostGit{local: git, live: wired.live, delivery: wired.delivery}, forge: thForge{}, rm: noRelease{}}
			if err := c.Cleanup(t.Context(), p, id, 7); err != nil {
				t.Fatal(err)
			}
			ref := "-C " + wired.delivery.Mirror(p) + " update-ref -d " + sched.RemoteRefPrefix + hgBranch
			if got := slices.ContainsFunc(git.argv, func(l string) bool { return strings.HasSuffix(l, ref) }); got != want {
				t.Errorf("git %q deletes the ref = %t, want %t", git.argv, got, want)
			}
		})
	}
}

// TestRH27TheMergeCleanupWaitsForTheHost covers SCENARIOS RH-27: the cleanup removes nothing on a host that is not up.
func TestRH27TheMergeCleanupWaitsForTheHost(t *testing.T) {
	r := newTHRig(t)
	rm := r.sd.Cleaner.(hostCleaner).rm
	r.spy.took()
	err := rm.ReleaseTask(t.Context(), sched.OnTaskHost(r.p, r.tasks[thTask1]), thTask1)
	if !errors.Is(err, sshexec.ErrHostUnreachable) {
		t.Errorf("ReleaseTask with an unprobed host = %v, want ErrHostUnreachable", err)
	}
	if got := r.spy.took(); len(got) != 0 {
		t.Errorf("called %v, want nothing", got)
	}
	open, err := r.st.OpenResources(t.Context(), thProject)
	if err != nil || !slices.ContainsFunc(open, func(res model.Resource) bool { return res.Locator == thTree(thTask1) }) {
		t.Errorf("open = %v, %v; want the worktree kept for the reaper", open, err)
	}
	if err := rm.ReleaseTask(t.Context(), sched.OnTaskHost(r.p, r.tasks[thTask3]), thTask3); err != nil {
		t.Errorf("ReleaseTask of the local task = %v, want nil", err)
	}
}
