package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

var errInjected = errors.New("injected write fault")

// hookedStore opens a store whose write hook records each call and fails the writes fail names.
func hookedStore(t *testing.T, fail map[int]bool) (*Store, *[]string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanin.db")
	seedFresh(t, path)
	var calls []string
	s, err := Open(context.Background(), path, clock.NewManual(t0), WithWriteHook(func(n int, op string) error {
		calls = append(calls, op)
		if len(calls) != n {
			t.Errorf("write hook call %d got n = %d", len(calls), n)
		}
		if fail[n] {
			return errInjected
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	return s, &calls
}

// see SCENARIOS SQ-14
func TestWriteHook(t *testing.T) {
	t.Run("SQ-14_the_hook_sees_every_write_with_its_count_and_op", func(t *testing.T) {
		s, calls := hookedStore(t, nil)
		ctx := context.Background()
		createTasks(t, s, "t1")
		lock := LockRequest{Project: project, Holder: holderA, Lease: time.Minute}
		if err := s.AcquireLock(ctx, lock); err != nil {
			t.Fatal(err)
		}
		if err := s.RenewLock(ctx, lock); err != nil {
			t.Fatal(err)
		}
		if err := s.ReleaseLock(ctx, project, holderA); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveEventCursors(ctx, map[string]int64{project: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Task(ctx, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"Transition(task_created)", "AcquireLock", "RenewLock", "ReleaseLock", "SaveEventCursors"}
		if diff := cmp.Diff(want, *calls); diff != "" {
			t.Errorf("write hook ops (-want +got):\n%s", diff)
		}
	})

	t.Run("SQ-14_a_fault_rolls_the_whole_transition_back", func(t *testing.T) {
		s, _ := hookedStore(t, map[int]bool{2: true})
		ctx := context.Background()
		createTasks(t, s, "t1")
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task("t2")); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
		})
		if !errors.Is(err, errInjected) {
			t.Fatalf("Transition = %v, want %v", err, errInjected)
		}
		if _, err := s.Task(ctx, "t2"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Task(t2) after the fault = %v, want ErrNotFound", err)
		}
		if got := eventTypes(t, s, "t2"); len(got) != 0 {
			t.Errorf("events of t2 after the fault = %v, want none", got)
		}
		if got, _ := s.Task(ctx, "t1"); got.State != model.TaskQueued {
			t.Errorf("t1 state after the fault = %s, want %s", got.State, model.TaskQueued)
		}
		if got := eventTypes(t, s, "t1"); !cmp.Equal(got, []model.EventType{model.EventTaskCreated}) {
			t.Errorf("events of t1 after the fault = %v, want only task_created", got)
		}
		createTasks(t, s, "t3")
	})

	t.Run("SQ-14_a_fault_on_a_single_statement_writes_nothing", func(t *testing.T) {
		s, _ := hookedStore(t, map[int]bool{2: true})
		ctx := context.Background()
		lock := LockRequest{Project: project, Holder: holderA, Lease: time.Minute}
		if err := s.AcquireLock(ctx, lock); err != nil {
			t.Fatal(err)
		}
		if err := s.ReleaseLock(ctx, project, holderA); !errors.Is(err, errInjected) {
			t.Fatalf("ReleaseLock = %v, want %v", err, errInjected)
		}
		var held *LockHeldError
		if err := s.AcquireLock(ctx, LockRequest{Project: project, Holder: holderB, Lease: time.Minute}); !errors.As(err, &held) {
			t.Errorf("AcquireLock by another holder = %v, want the lock still held", err)
		}
	})

	t.Run("SQ-14_the_read_hook_sees_each_query_and_its_error_fails_the_read", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		var queries []string
		fail := false
		s, err := Open(context.Background(), path, clock.NewManual(t0), WithReadHook(func(query string) error {
			queries = append(queries, query)
			if fail {
				return errInjected
			}
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		ctx := context.Background()
		createTasks(t, s, "t1")
		queries = nil
		if _, err := s.Task(ctx, "t1"); err != nil {
			t.Fatal(err)
		}
		if len(queries) == 0 {
			t.Fatal("Task ran no query through the read hook")
		}
		fail = true
		if _, err := s.Task(ctx, "t1"); !errors.Is(err, errInjected) {
			t.Errorf("Task under a failing read hook = %v, want %v", err, errInjected)
		}
		fail = false
		if _, err := s.Task(ctx, "t1"); err != nil {
			t.Errorf("Task after the hook stopped failing = %v, want nil", err)
		}
	})

	t.Run("SQ-14_without_a_hook_no_option_reports_one", func(t *testing.T) {
		if WriteHooked(WithoutSync()) {
			t.Error("WriteHooked(WithoutSync()) = true, want false")
		}
		if !WriteHooked(WithoutSync(), WithWriteHook(func(int, string) error { return nil })) {
			t.Error("WriteHooked(WithWriteHook(...)) = false, want true")
		}
	})
}
