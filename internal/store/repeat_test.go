package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	headOld      = "c0ffee1"
	headNew      = "c0ffee2"
	repeatBranch = "feat/x"
)

// seedRun creates task t1 with run r1.
func seedRun(t *testing.T, s *Store) {
	t.Helper()
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
	})
}

func readRepeats(t *testing.T, s *Store) []Repeat {
	t.Helper()
	got, err := s.Repeats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// see SCENARIOS RP-60, RP-62: a stored repeat survives a reopen of the store, a second refusal keeps one row with the
// newest head, and a start is taken once.
func TestRP60RepeatRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	s := openStore(t, path, clk)
	seedRun(t, s)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.PutRepeat(ctx, Repeat{RunID: "r1", Kind: RepeatVerify, Head: headOld}); err != nil {
			return err
		}
		if err := tx.PutRepeat(ctx, Repeat{RunID: "r1", Kind: RepeatVerify, Head: headNew}); err != nil {
			return err
		}
		return tx.PutRepeat(ctx, Repeat{RunID: "r1", Kind: RepeatPush, Head: headNew, Branch: repeatBranch, Title: "T",
			Body: "B"})
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, path, clk)
	want := []Repeat{{RunID: "r1", Kind: RepeatPush, Head: headNew, Branch: repeatBranch, Title: "T", Body: "B", Since: t0},
		{RunID: "r1", Kind: RepeatVerify, Head: headNew, Since: t0}}
	if diff := cmp.Diff(want, readRepeats(t, s)); diff != "" {
		t.Errorf("repeats after a reopen (-want +got):\n%s", diff)
	}
	if has, err := s.HasRepeat(ctx, "r1"); err != nil || !has {
		t.Errorf("HasRepeat = %v, %v; want true", has, err)
	}
	for i, want := range []bool{true, false} {
		var (
			took bool
			got  Repeat
		)
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			got, took, err = tx.StartRepeat(ctx, "r1", RepeatVerify)
			return err
		})
		if took != want {
			t.Errorf("StartRepeat #%d = %v, want %v", i+1, took, want)
		}
		wantRow := Repeat{RunID: "r1", Kind: RepeatVerify, Head: headNew, Since: t0, Started: true}
		if took && !cmp.Equal(got, wantRow) {
			t.Errorf("StartRepeat row = %+v, want the stored newest %+v", got, wantRow)
		}
	}
	if got := readRepeats(t, s); !got[1].Started || got[0].Started {
		t.Errorf("repeats = %+v, want only the verify started", got)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropRepeat(ctx, "r1", RepeatVerify) })
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropRepeat(ctx, "r1", RepeatPush) })
	if has, err := s.HasRepeat(ctx, "r1"); err != nil || has || len(readRepeats(t, s)) != 0 {
		t.Errorf("after the drops: HasRepeat = %v, %v; want none left", has, err)
	}
}

// see SCENARIOS RP-62: the repeats of a run go when the run ends and when its task ends.
func TestRP62RepeatsEndWithTheRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(ctx context.Context, tx *Tx) error
	}{
		{name: "run_ends", end: func(ctx context.Context, tx *Tx) error {
			return tx.SetRunState(ctx, "r1", model.RunCanceled, "gone")
		}},
		{name: "task_ends", end: func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "gone")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			seedRun(t, s)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.PutRepeat(ctx, Repeat{RunID: "r1", Kind: RepeatVerify, Head: "h"})
			})
			mustTx(t, s, tc.end)
			if got := readRepeats(t, s); len(got) != 0 {
				t.Errorf("repeats = %+v, want none", got)
			}
		})
	}
}

// see SCENARIOS RP-60: a repeat of an unknown run or kind is refused.
func TestRP60RepeatRefusesBadRows(t *testing.T) {
	s, _ := newStore(t)
	seedRun(t, s)
	for _, r := range []Repeat{{RunID: "r-unknown", Kind: RepeatVerify, Head: "h"}, {RunID: "r1", Kind: "bogus-kind", Head: "h"},
		{RunID: "r1", Kind: RepeatVerify}} {
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error { return tx.PutRepeat(ctx, r) })
		if err == nil {
			t.Errorf("PutRepeat(%+v) = nil, want a refusal", r)
		}
	}
}

// see SCENARIOS RP-62: a replay ends or keeps only the row it started; a newer call stored meanwhile stays untouched.
func TestRP62ReplayKeepsANewerCall(t *testing.T) {
	s, _ := newStore(t)
	seedRun(t, s)
	start := func() bool {
		var took bool
		mustTx(t, s, func(ctx context.Context, tx *Tx) (err error) {
			_, took, err = tx.StartRepeat(ctx, "r1", RepeatVerify)
			return err
		})
		return took
	}
	put := func(head string) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.PutRepeat(ctx, Repeat{RunID: "r1", Kind: RepeatVerify, Head: head})
		})
	}
	put(headOld)
	if !start() {
		t.Fatal("StartRepeat = false, want the row started")
	}
	put(headNew)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.UnstartRepeat(ctx, "r1", RepeatVerify) })
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropStartedRepeat(ctx, "r1", RepeatVerify) })
	if got := readRepeats(t, s); len(got) != 1 || got[0].Head != headNew || got[0].Started {
		t.Fatalf("repeats = %+v, want the newer call kept unstarted", got)
	}
	start()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.UnstartRepeat(ctx, "r1", RepeatVerify) })
	if got := readRepeats(t, s); len(got) != 1 || got[0].Started {
		t.Fatalf("repeats = %+v, want the started row unstarted", got)
	}
	start()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropStartedRepeat(ctx, "r1", RepeatVerify) })
	if got := readRepeats(t, s); len(got) != 0 {
		t.Errorf("repeats = %+v, want the started row dropped", got)
	}
}
