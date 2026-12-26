package verify

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const bookHead = "abc123"

var (
	revParse  = []string{gitProgram, "rev-parse", "HEAD"}
	statusCmd = []string{gitProgram, "status", "--porcelain", "--untracked-files=normal"}
)

func bookService(t *testing.T, r *testutil.RecordingRunner, book *Book) *Service {
	t.Helper()
	s := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{"r1": projAlpha}),
		project(projAlpha, config.HostLocal, lint, unit))
	s.d.Book = book
	return s
}

// TestRecordGT14 covers SCENARIOS GT-14: a tier run on a clean head records one status per step that ran.
func TestRecordGT14(t *testing.T) {
	ctx := context.Background()
	t.Run("GT-14_a_passing_tier_records_success_per_step", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(revParse, testutil.Reply{Stdout: bookHead + "\n"})
		r.Expect(statusCmd, testutil.Reply{})
		r.Expect(sh("make lint"), testutil.Reply{})
		r.Expect(sh("make test"), testutil.Reply{})
		book := NewBook()
		if _, err := bookService(t, r, book).Run(ctx, "r1", testToken); err != nil {
			t.Fatal(err)
		}
		want := []StepStatus{{Name: stepLint, State: forge.StatusSuccess, Summary: DescriptionPass},
			{Name: stepTest, State: forge.StatusSuccess, Summary: DescriptionPass}}
		if diff := cmp.Diff(want, book.Unposted(projAlpha, bookHead)); diff != "" {
			t.Errorf("recorded (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-14_a_failing_step_records_failure_and_nothing_after_it", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(revParse, testutil.Reply{Stdout: bookHead + "\n"})
		r.Expect(statusCmd, testutil.Reply{})
		r.Expect(sh("make lint"), testutil.Reply{ExitCode: 2, Stderr: "boom\n"})
		book := NewBook()
		if _, err := bookService(t, r, book).Run(ctx, "r1", testToken); err != nil {
			t.Fatal(err)
		}
		want := []StepStatus{{Name: stepLint, State: forge.StatusFailure, Summary: "exit 2"}}
		if diff := cmp.Diff(want, book.Unposted(projAlpha, bookHead)); diff != "" {
			t.Errorf("recorded (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-14_a_dirty_tree_records_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(revParse, testutil.Reply{Stdout: bookHead + "\n"})
		r.Expect(statusCmd, testutil.Reply{Stdout: " M main.go\n"})
		r.Expect(sh("make lint"), testutil.Reply{})
		r.Expect(sh("make test"), testutil.Reply{})
		book := NewBook()
		if _, err := bookService(t, r, book).Run(ctx, "r1", testToken); err != nil {
			t.Fatal(err)
		}
		if got := book.Unposted(projAlpha, bookHead); got != nil || book.HasUnposted(projAlpha) {
			t.Errorf("recorded %v, want nothing for a dirty tree", got)
		}
	})
}

func TestBookGT14(t *testing.T) {
	steps := []StepStatus{{Name: stepLint, State: forge.StatusSuccess, Summary: DescriptionPass}}
	t.Run("GT-14_posted_heads_are_not_posted_again", func(t *testing.T) {
		b := NewBook()
		b.Record(projAlpha, bookHead, steps)
		if !b.HasUnposted(projAlpha) || b.HasUnposted("beta") {
			t.Fatal("HasUnposted wrong before the post")
		}
		b.MarkPosted(projAlpha, bookHead)
		if b.HasUnposted(projAlpha) || b.Unposted(projAlpha, bookHead) != nil {
			t.Error("a posted head is still unposted")
		}
		b.Record(projAlpha, bookHead, steps)
		if !b.HasUnposted(projAlpha) {
			t.Error("a new tier run of the head is not posted again")
		}
	})
	t.Run("GT-14_the_book_keeps_a_bounded_number_of_heads", func(t *testing.T) {
		b := NewBook()
		for i := range BookHeads + 5 {
			b.Record(projAlpha, string(rune('a'+i%26))+string(rune('0'+i/26)), steps)
		}
		if n := b.size(); n != BookHeads {
			t.Errorf("book holds %d heads, want %d", n, BookHeads)
		}
	})
}
