package deploy

import (
	"errors"
	"os"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS DP-1: the merged and deployed commits are recorded, each leaving the other.
func TestMarkKeepsTheOtherField(t *testing.T) {
	dir := t.TempDir()
	if err := Mark(dir, "abc123", false); err != nil {
		t.Fatal(err)
	}
	if err := Mark(dir, "abc1", true); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(State{Merged: "abc123", Deployed: "abc1"}, got); diff != "" {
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
	if err := Mark(t.TempDir(), "main", false); !errors.Is(err, ErrBadCommit) {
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
// deploy clears every pending task and keeps the commits; a corrupt record is an error.
func TestDP16PendingMergedTasks(t *testing.T) {
	dir := t.TempDir()
	steps := []struct {
		name string
		do   func() error
		want State
	}{
		{"t1 merged", func() error { return MarkMerged(dir, "aaa1", "t1") },
			State{Merged: "aaa1", Pending: []Pending{{Task: "t1", Commit: "aaa1"}}}},
		{"t2 merged", func() error { return MarkMerged(dir, "aaa2", "t2") },
			State{Merged: "aaa2", Pending: []Pending{{Task: "t1", Commit: "aaa1"}, {Task: "t2", Commit: "aaa2"}}}},
		{"t1 merged again", func() error { return MarkMerged(dir, "aaa3", "t1") },
			State{Merged: "aaa3", Pending: []Pending{{Task: "t1", Commit: "aaa3"}, {Task: "t2", Commit: "aaa2"}}}},
		{"no task", func() error { return MarkMerged(dir, "aaa4", "") },
			State{Merged: "aaa4", Pending: []Pending{{Task: "t1", Commit: "aaa3"}, {Task: "t2", Commit: "aaa2"}}}},
		{"deployed", func() error { return Mark(dir, "aaa4", true) }, State{Merged: "aaa4", Deployed: "aaa4"}},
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
