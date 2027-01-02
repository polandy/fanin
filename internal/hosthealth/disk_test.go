package hosthealth

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
)

// see SCENARIOS LD-5: host-probe is asked for the filesystems of a host's paths only once an answer has given a
// protocol number; a probe that fails makes the next one ask without them again.
func TestLD5DisksAreAskedOnlyAfterAnAnswer(t *testing.T) {
	h := w1
	h.Disks = []string{"/srv/work", "/srv/trees"}
	clk, ssh := clock.NewManual(t0), &fakeSSH{out: answerUp}
	arms := make(chan time.Duration, 8)
	m := New([]Host{h}, Deps{Runner: ssh, Clock: clk, Version: build, Protocol: maxProtocol,
		MinProtocol: minProtocol, Record: func(context.Context, Change) error { return nil },
		Log: slog.New(slog.DiscardHandler)})
	m.onArm = func(_ string, d time.Duration) { arms <- d }
	m.Start(context.Background(), fakeTunnel{})
	t.Cleanup(m.Stop)

	step := func() {
		clk.Advance(<-arms)
		d := <-arms
		arms <- d
	}
	// the remote command is one ssh word: '/bin/fanin' 'host-probe' ...; look for the disk flags in it.
	diskFlags := func(cmd int) []string {
		var got []string
		words := strings.Fields(ssh.calls[cmd].Argv[len(ssh.calls[cmd].Argv)-1])
		for i, w := range words {
			if w == "'"+"--"+FlagDisk+"'" && i+1 < len(words) {
				got = append(got, strings.Trim(words[i+1], "'"))
			}
		}
		return got
	}
	step() // the first probe: no answer yet
	if got := diskFlags(0); len(got) != 0 {
		t.Errorf("first probe asks %v, want no disk paths", got)
	}
	step() // the second: w1 answered protocol 6
	if diff := cmp.Diff(h.Disks, diskFlags(1)); diff != "" {
		t.Errorf("second probe disk paths (-want +got):\n%s", diff)
	}
	ssh.set("", errors.New("curl: refused"))
	step() // a failed probe still asks, by the answer before it
	if diff := cmp.Diff(h.Disks, diskFlags(2)); diff != "" {
		t.Errorf("failing probe disk paths (-want +got):\n%s", diff)
	}
	ssh.set(answerUp, nil)
	step() // the failed probe forgot the number
	if got := diskFlags(3); len(got) != 0 {
		t.Errorf("probe after a failed one asks %v, want no disk paths", got)
	}
	step()
	if diff := cmp.Diff(h.Disks, diskFlags(4)); diff != "" {
		t.Errorf("probe after the answer is back (-want +got):\n%s", diff)
	}
}

// srvDir is the one directory of the fake filesystem below the root.
const srvDir = "/srv"

// see SCENARIOS LD-5: a path that does not exist yet is measured at its nearest existing parent; one that cannot be
// read at all has no entry, and the order of the answer follows the order it was asked in.
func TestLD5MeasureOfAPathNotThereYetIsItsNearestParents(t *testing.T) {
	free := map[string]uint64{srvDir: 100, "/": 5}
	statfs := func(path string) (uint64, uint64, error) {
		f, ok := free[path]
		if !ok {
			return 0, 0, errors.New("not a directory")
		}
		return f, 1000, nil
	}
	var missing StatfsFunc = func(path string) (uint64, uint64, error) {
		if _, ok := free[path]; !ok {
			return 0, 0, fs.ErrNotExist
		}
		return statfs(path)
	}
	got := Measure(missing, []string{"/srv/work/deep", "/", srvDir, "no-such-thing/x"})
	want := []Disk{{Path: "/srv/work/deep", Free: 100, Total: 1000}, {Path: "/", Free: 5, Total: 1000},
		{Path: srvDir, Free: 100, Total: 1000}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("measured (-want +got):\n%s", diff)
	}
	if got := Measure(statfs, []string{"/srv/work"}); got != nil {
		t.Errorf("a path whose first readable answer is not a missing file = %v, want no entry", got)
	}
}
