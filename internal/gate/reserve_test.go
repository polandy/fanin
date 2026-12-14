package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const migReserved = "internal/store/migrations/0063_mine.sql"

// reserveForge is a seriesForge whose added-file read can fail and counts its calls.
type reserveForge struct {
	*seriesForge
	addedErr error
	reads    int
}

func (f *reserveForge) AddedFiles(ctx context.Context, repo string, pr int) ([]string, error) {
	f.reads++
	if f.addedErr != nil {
		return nil, f.addedErr
	}
	return f.seriesForge.AddedFiles(ctx, repo, pr)
}

func reserveTarget(t *testing.T, numbers map[string][]int) gate.Target {
	t.Helper()
	tg := seriesTarget(t)
	tg.Reserved = &gate.Reserved{Task: taskID, Numbers: numbers}
	return tg
}

func newReserveForge(added ...string) *reserveForge {
	return &reserveForge{seriesForge: &seriesForge{fakeForge: answer(openPR()), added: added}}
}

// see SCENARIOS CH-53
func TestReserveGuard(t *testing.T) {
	mine := map[string][]int{`migrations/(\d{4})_`: {63}}
	t.Run("CH-53_a_number_the_task_did_not_reserve_is_RED", func(t *testing.T) {
		f := newReserveForge(migReserved, migOther)
		res, err := gate.Read(context.Background(), f, reserveTarget(t, mine))
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if res.Verdict != gate.Red || res.Cause != gate.CauseReserve || res.Head != headSHA {
			t.Fatalf("Read = %+v, want RED %s on %s", res, gate.CauseReserve, headSHA)
		}
		if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], migOther) ||
			!strings.Contains(res.Reasons[0], "fanin_reserve") {
			t.Errorf("reasons = %q, want one naming %s and fanin_reserve", res.Reasons, migOther)
		}
	})
	t.Run("CH-53_a_task_without_reservations_adding_a_numbered_file_is_RED", func(t *testing.T) {
		res, err := gate.Read(context.Background(), newReserveForge(migReserved), reserveTarget(t, nil))
		if err != nil || res.Verdict != gate.Red || res.Cause != gate.CauseReserve {
			t.Fatalf("Read = %+v, %v; want RED %s", res, err, gate.CauseReserve)
		}
	})
	t.Run("CH-53_reserved_numbers_keep_the_verdict", func(t *testing.T) {
		f := newReserveForge(migReserved, docFile)
		res, err := gate.Read(context.Background(), f, reserveTarget(t, mine))
		if err != nil || res.Verdict != gate.Green {
			t.Errorf("Read = %v, %v; want GREEN", res, err)
		}
	})
	t.Run("CH-53_an_unreadable_file_list_is_an_error_never_a_verdict", func(t *testing.T) {
		f := newReserveForge(migReserved)
		f.addedErr = errBroken
		if _, err := gate.Read(context.Background(), f, reserveTarget(t, mine)); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("CH-53_off_without_reservations_reads_nothing", func(t *testing.T) {
		f := newReserveForge(migOther)
		res, err := gate.Read(context.Background(), f, seriesTarget(t))
		if err != nil || res.Verdict != gate.Green || f.reads != 0 {
			t.Errorf("Read = %v, %v after %d reads; want GREEN and no read", res, err, f.reads)
		}
	})
	t.Run("CH-53_a_forge_that_cannot_list_added_files_is_an_error", func(t *testing.T) {
		tg := reserveTarget(t, mine)
		if _, err := gate.Read(context.Background(), answer(openPR()), tg); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})
}

var _ forge.AddedFiles = (*reserveForge)(nil)
