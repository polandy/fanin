package review_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// failedFirst is the directory of texts after a first review call on the head that timed out.
func failedFirst(t *testing.T) review.Texts {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Err: runtime.ErrTimeout})
	s := newSetup(rr, newForge(nil))
	s.texts = review.Texts(t.TempDir())
	if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
		t.Fatal("the first review call gave no error")
	}
	return s.texts
}

// see SCENARIOS OC-85
func TestNotReadyOfAnEarlierCallOC85(t *testing.T) {
	old := comment(8, notReadyBody)
	t.Run("OC-85_the_next_call_names_its_blockers_and_a_not_ready_that_lists_them_is_the_verdict", func(t *testing.T) {
		s, rr := againOn(t, failedFirst(t), []forge.Comment{old}, notReadyBody, 1)
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady || strings.Contains(got.Text, "review run failed") {
			t.Errorf("Review = %+v, %v; want the run's own not ready", got, err)
		}
		if p := promptOf(t, rr, 0); !strings.Contains(p, firstBlocker) {
			t.Errorf("the first prompt lacks the blocker of the earlier call:\n%s", p)
		}
	})
	t.Run("OC-85_a_plain_comment_since_the_earlier_call_holds_nothing", func(t *testing.T) {
		s, _ := againOn(t, failedFirst(t), []forge.Comment{comment(8, "Pushed the fix.")}, readyBody, 1)
		if got, err := s.reviewer().Review(context.Background(), request()); err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %+v, %v; want ready", got, err)
		}
	})
	t.Run("OC-85_a_posted_verdict_ends_the_memory_of_the_head", func(t *testing.T) {
		s, _ := againOn(t, failedFirst(t), []forge.Comment{old}, readyBody, 2)
		if got, err := s.reviewer().Review(context.Background(), request()); err != nil || got.Verdict != review.NotReady {
			t.Fatalf("Review = %+v, %v; want not ready", got, err)
		}
		s, _ = againOn(t, s.texts, []forge.Comment{old}, readyBody, 1)
		if got, err := s.reviewer().Review(context.Background(), request()); err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %+v, %v; want a later review free to be ready, as the ledger holds the blockers", got, err)
		}
	})
	t.Run("OC-85_a_memory_that_stays_on_disk_is_logged_and_keeps_the_verdict", func(t *testing.T) {
		logs := captureLog(t)
		s, _ := againOn(t, review.Texts(t.TempDir()), nil, readyBody, 1)
		stuck := func() {
			err := os.Remove(startFile(s.texts))
			if err = errors.Join(err, os.MkdirAll(filepath.Join(startFile(s.texts), "x"), 0o700)); err != nil {
				t.Error(err)
			}
		}
		got, err := s.reviewerOn(onStatus{s.forge, stuck}).Review(context.Background(), request())
		if err != nil || got.Verdict != review.Ready || !strings.Contains(logs.String(), review.StartKept) {
			t.Errorf("Review = %+v, %v; want ready and a log line, log %q", got, err, logs.String())
		}
	})
	t.Run("OC-85_another_head_starts_afresh", func(t *testing.T) {
		texts := review.Texts(t.TempDir())
		writeStart(t, texts, `{"head":"`+newSHA+`","comments":[]}`)
		s, _ := againOn(t, texts, []forge.Comment{old}, readyBody, 1)
		if got, err := s.reviewer().Review(context.Background(), request()); err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %+v, %v; want ready", got, err)
		}
	})
	t.Run("OC-85_an_unreadable_memory_starts_no_run", func(t *testing.T) {
		texts := review.Texts(t.TempDir())
		writeStart(t, texts, "junk")
		s, rr := againOn(t, texts, nil, readyBody, 0)
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, review.ErrUnreadable) ||
			!strings.Contains(err.Error(), ".start.json") {
			t.Errorf("err = %v, want ErrUnreadable that names the file", err)
		}
		rr.Done()
		if err := os.Remove(startFile(texts)); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(startFile(texts), 0o700); err != nil {
			t.Fatal(err)
		}
		s, _ = againOn(t, texts, nil, readyBody, 0)
		if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
			t.Error("Review = nil error for a memory that cannot be read")
		}
	})
	t.Run("OC-85_a_not_ready_text_that_cannot_be_kept_posts_nothing", func(t *testing.T) {
		texts := failedFirst(t)
		if err := os.MkdirAll(filepath.Join(string(texts), project, strconv.Itoa(number)+".json", "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		s, _ := againOn(t, texts, []forge.Comment{old}, readyBody, 2)
		if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
			t.Error("Review = nil, want the failed write")
		}
		if st := s.forge.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
}

// onStatus is a fakeForge that calls then before it takes a status.
type onStatus struct {
	*fakeForge
	then func()
}

func (f onStatus) PostStatus(ctx context.Context, st forge.Status) error {
	f.then()
	return f.fakeForge.PostStatus(ctx, st)
}

// againOn is a later review call over texts: the PR holds thread, and each of the runs posts or edits own.
func againOn(t *testing.T, texts review.Texts, thread []forge.Comment, own string, runs int) (*setup,
	*testutil.RecordingRunner) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	replies, lists := make([]testutil.Reply, runs), [][]forge.Comment{thread}
	for i := range replies {
		replies[i] = testutil.Reply{Stdout: okJSON}
		lists = append(lists, append([]forge.Comment{comment(9, own+strings.Repeat("\n", i))}, thread...))
	}
	scriptOK(rr, replies...)
	s := newSetup(rr, newForge(lists...))
	s.texts = texts
	return s, rr
}

func startFile(texts review.Texts) string {
	return filepath.Join(string(texts), project, strconv.Itoa(number)+".start.json")
}

func writeStart(t *testing.T, texts review.Texts, raw string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(startFile(texts)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(startFile(texts), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}
