package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const remoteMirror = "/state/mirrors/build1/alpha.git"

func remoteProject() config.Project {
	return config.Project{Name: project, Path: "/srv/fanin/alpha", Host: "build1"}
}

// A remote project's repo comes from the mirror's origin, never from the host's clone (RH-8).
// see SCENARIOS RH-8
func TestForgeRepoOfRemoteProjectReadsTheMirrorRH8(t *testing.T) {
	r := testutil.NewRecordingRunner(t)
	r.Expect([]string{gitProgram, "-C", remoteMirror, gitRemote, gitGetURL, mirrorRemote}, testutil.Reply{Stdout: originURL})
	f := &forges{runner: r, mirrorDir: func(config.Project) string { return remoteMirror }}
	got, err := f.repo(context.Background(), remoteProject())
	if err != nil || got != prRepo {
		t.Fatalf("repo = %q, %v; want o/r", got, err)
	}
	r.Done()
}

func TestForgeRepoOfLocalProjectKeepsItsCheckoutRH8(t *testing.T) {
	r := testutil.NewRecordingRunner(t)
	r.Expect([]string{gitProgram, "-C", "/work/alpha", gitRemote, gitGetURL, mirrorRemote}, testutil.Reply{Stdout: originURL})
	f := &forges{runner: r, mirrorDir: func(config.Project) string { t.Error("local project asked for a mirror"); return "" }}
	p := config.Project{Name: project, Path: "/work/alpha", Host: config.HostLocal}
	if got, err := f.repo(context.Background(), p); err != nil || got != prRepo {
		t.Fatalf("repo = %q, %v; want o/r", got, err)
	}
	r.Done()
}

func TestForgeRepoOfRemoteProjectFailsClosedRH8(t *testing.T) {
	t.Run("no mirror wired", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		_, err := (&forges{runner: r}).repo(context.Background(), remoteProject())
		if !errors.Is(err, errNoMirror) || !strings.Contains(err.Error(), "alpha") {
			t.Fatalf("repo = %v, want errNoMirror naming the project", err)
		}
		r.Done()
	})
	t.Run("mirror unreadable", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect([]string{gitProgram, "-C", remoteMirror, gitRemote, gitGetURL, mirrorRemote},
			testutil.Reply{Err: &runtime.ExitError{Argv: []string{gitProgram}, Code: 128}})
		f := &forges{runner: r, mirrorDir: func(config.Project) string { return remoteMirror }}
		_, err := f.repo(context.Background(), remoteProject())
		if err == nil || !strings.Contains(err.Error(), remoteMirror) {
			t.Fatalf("repo = %v, want an error naming the mirror", err)
		}
		r.Done()
	})
}
