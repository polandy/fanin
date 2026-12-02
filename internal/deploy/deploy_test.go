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
	if s, err := Read(dir); err != nil || s != (State{}) {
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
