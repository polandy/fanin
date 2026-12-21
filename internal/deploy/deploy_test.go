package deploy

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// deployedAt is the time the tests stamp a deploy with.
var deployedAt = time.Date(2026, 12, 21, 8, 14, 0, 0, time.UTC)

// see SCENARIOS DP-1: the merged and deployed commits are recorded, each leaving the other.
func TestMarkKeepsTheOtherField(t *testing.T) {
	dir := t.TempDir()
	if err := Mark(dir, "abc123", false, deployedAt); err != nil {
		t.Fatal(err)
	}
	if err := Mark(dir, "abc1", true, deployedAt); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(State{Merged: "abc123", Deployed: "abc1", DeployedAt: deployedAt}, got); diff != "" {
		t.Fatalf("state (-want +got):\n%s", diff)
	}
}

// see SCENARIOS DP-1: a missing record is empty, a corrupt one an error, a bad commit is refused.
func TestReadFailures(t *testing.T) {
	dir := t.TempDir()
	if s, err := Read(dir); err != nil || len(s.Pending) != 0 || s.Merged != "" || s.Deployed != "" {
		t.Fatalf("missing: %+v, %v", s, err)
	}
	if err := os.WriteFile(Path(dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("corrupt record read without error")
	}
	if err := Mark(t.TempDir(), "main", false, deployedAt); !errors.Is(err, ErrBadCommit) {
		t.Fatalf("Mark(main) = %v, want ErrBadCommit", err)
	}
}

// see SCENARIOS DP-2: a daemon on another commit than the merged head is behind.
func TestBehind(t *testing.T) {
	for _, c := range []struct {
		name, running string
		s             State
		want          bool
	}{
		{"no_record", "abc", State{}, false},
		{"same", "abcdef123456", State{Merged: "abcdef1234567890"}, false},
		{"behind", "abc", State{Merged: "def"}, true},
		{"unknown_running", "unknown", State{Merged: "def"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Behind(c.running, c.s); got != c.want {
				t.Fatalf("Behind(%q, %+v) = %v, want %v", c.running, c.s, got, c.want)
			}
		})
	}
}

// see SCENARIOS DP-16: the merge of a task records it as pending once, with its newest merge commit; recording a
// deploy clears the pending tasks it covers and keeps the commits; a corrupt record is an error.
const (
	c1 = "aaa1"
	c2 = "aaa2"
	c3 = "aaa3"
	c4 = "aaa4"
)

func TestDP16PendingMergedTasks(t *testing.T) {
	dir := t.TempDir()
	steps := []struct {
		name string
		do   func() error
		want State
	}{
		{"t1 merged", func() error { return MarkMerged(dir, c1, "t1") },
			State{Merged: c1, Pending: []Pending{{Task: "t1", Commit: c1}}}},
		{"t2 merged", func() error { return MarkMerged(dir, c2, "t2") },
			State{Merged: c2, Pending: []Pending{{Task: "t1", Commit: c1}, {Task: "t2", Commit: c2}}}},
		{"t1 merged again", func() error { return MarkMerged(dir, c3, "t1") },
			State{Merged: c3, Pending: []Pending{{Task: "t1", Commit: c3}, {Task: "t2", Commit: c2}}}},
		{"no task", func() error { return MarkMerged(dir, c4, "") },
			State{Merged: c4, Pending: []Pending{{Task: "t1", Commit: c3}, {Task: "t2", Commit: c2}}}},
		{"deployed", func() error { return Mark(dir, c4, true, deployedAt) },
			State{Merged: c4, Deployed: c4, DeployedAt: deployedAt, Pending: []Pending{{Task: "t1", Commit: c3}, {Task: "t2", Commit: c2}}}},
		{"deployed covering", func() error {
			return MarkDeployed(dir, c4, deployedAt, func(string) (bool, error) { return true, nil })
		},
			State{Merged: c4, Deployed: c4, DeployedAt: deployedAt}},
	}
	for _, c := range steps {
		t.Run(c.name, func(t *testing.T) {
			if err := c.do(); err != nil {
				t.Fatal(err)
			}
			got, err := Read(dir)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Fatalf("state (-want +got):\n%s", diff)
			}
		})
	}
	if err := os.WriteFile(Path(dir), []byte(`{"pending":[`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := MarkMerged(dir, "aaa5", "t3"); err == nil {
		t.Error("MarkMerged on a corrupt record succeeded")
	}
	if err := MarkMerged(t.TempDir(), "main", "t3"); !errors.Is(err, ErrBadCommit) {
		t.Errorf("MarkMerged(main) = %v, want ErrBadCommit", err)
	}
}

// see SCENARIOS DP-16: recording a deploy clears only the pending tasks whose merge the deployed commit covers; a
// task merged after the built commit stays pending; a covered-check error keeps the record unchanged.
func TestDP16DeployedKeepsLaterMerges(t *testing.T) {
	dir := t.TempDir()
	for _, m := range [][2]string{{c1, "t1"}, {c2, "t2"}, {c3, "t3"}} {
		if err := MarkMerged(dir, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	covered := func(commit string) (bool, error) { return commit != c3, nil }
	if err := MarkDeployed(dir, c2, deployedAt, covered); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := State{Merged: c3, Deployed: c2, DeployedAt: deployedAt, Pending: []Pending{{Task: "t3", Commit: c3}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("state (-want +got):\n%s", diff)
	}
	boom := errors.New("git failed")
	failing := func(string) (bool, error) { return false, boom }
	if err := MarkDeployed(dir, c3, deployedAt, failing); !errors.Is(err, boom) {
		t.Fatalf("MarkDeployed with a failing check = %v, want %v", err, boom)
	}
	if after, _ := Read(dir); !cmp.Equal(want, after) {
		t.Errorf("a failed check changed the record: %+v", after)
	}
	if err := MarkDeployed(dir, "main", deployedAt, covered); !errors.Is(err, ErrBadCommit) {
		t.Errorf("MarkDeployed(main) = %v, want ErrBadCommit", err)
	}
}

// see SCENARIOS DP-16: without a covered check only the entries at the deployed commit are cleared.
func TestDP16DeployedWithoutCheck(t *testing.T) {
	dir := t.TempDir()
	for _, m := range [][2]string{{c1, "t1"}, {c2, "t2"}} {
		if err := MarkMerged(dir, m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := Mark(dir, c1, true, deployedAt); err != nil {
		t.Fatal(err)
	}
	got, _ := Read(dir)
	want := State{Merged: c2, Deployed: c1, DeployedAt: deployedAt, Pending: []Pending{{Task: "t2", Commit: c2}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("state (-want +got):\n%s", diff)
	}
}

// see SCENARIOS DP-20: a merge mark leaves the time of the last deploy, a deploy replaces it.
func TestDeployedAtSurvivesAMergeAndMovesWithADeploy(t *testing.T) {
	dir := t.TempDir()
	later := deployedAt.Add(time.Hour)
	for _, step := range []func() error{
		func() error { return Mark(dir, "abc1", true, deployedAt) },
		func() error { return MarkMerged(dir, "abc2", "t1") },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Read(dir)
	if err != nil || !got.DeployedAt.Equal(deployedAt) {
		t.Fatalf("after a merge DeployedAt = %v, %v, want %v", got.DeployedAt, err, deployedAt)
	}
	if err := MarkDeployed(dir, "abc2", later, func(string) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	if got, err = Read(dir); err != nil || !got.DeployedAt.Equal(later) {
		t.Fatalf("after a deploy DeployedAt = %v, %v, want %v", got.DeployedAt, err, later)
	}
}
