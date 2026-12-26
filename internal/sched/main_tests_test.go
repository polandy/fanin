package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// fakeMainTests answers a test's result on main from res, or fails with err, and records the tests it was asked for.
type fakeMainTests struct {
	mu   sync.Mutex
	res  MainTest
	err  error
	asks []string
}

func (f *fakeMainTests) TestsOnMain(_ context.Context, _ config.Project, tests []string) (map[string]MainTest, error) {
	offLoop("MainTests.TestsOnMain")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, tests...)
	out := map[string]MainTest{}
	for _, test := range tests {
		out[test] = f.res
	}
	return out, f.err
}

// see SCENARIOS GH-58
func TestSuspectOnMain(t *testing.T) {
	parallel(t)
	const shared = "ex.com/p.TestShared"
	const log = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestShared (0.01s)\n" +
		"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
	const head = "abc1234"
	two := func(t *testing.T, mt *fakeMainTests) (*mergeRig, model.Run, model.Run, string) {
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: log}
		r.mainTests = mt
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		text := r.redRound(a1, 1)
		if _, err := r.s.recordFailingTests(t.Context(), r.cfg.Projects[0], a2, digest.Parse(log)); err != nil {
			t.Fatal(err)
		}
		return r, a1, a2, text
	}

	t.Run("GH-58_a_test_green_on_main_nudges_the_branch_and_queues_no_task", func(t *testing.T) {
		r, _, _, text := two(t, &fakeMainTests{res: MainTest{Head: head, Passed: true}})
		if want := fmt.Sprintf(MainGreenNote, shared, head); !strings.Contains(text, want) {
			t.Errorf("fix nudge = %q, want %q", text, want)
		}
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
		want := []string{fmt.Sprintf(MainGreenDetail, shared, head)}
		for _, id := range []model.TaskID{"a1", "a2"} {
			if diff := cmp.Diff(want, r.events(id, model.EventSuspectTest)); diff != "" {
				t.Errorf("%s suspect events mismatch (-want +got):\n%s", id, diff)
			}
		}
		if diff := cmp.Diff([]string{"nudge-fix"}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudge events mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-58_a_test_red_on_main_queues_exactly_one_fix_task", func(t *testing.T) {
		r, _, _, text := two(t, &fakeMainTests{res: MainTest{Head: head}})
		if strings.Contains(text, "passes on main") {
			t.Errorf("fix nudge = %q, want no passes-on-main note", text)
		}
		fixes := r.fixTasks()
		if len(fixes) != 1 || !strings.Contains(fixes[0].Title, shared) {
			t.Fatalf("fix tasks = %v, want one for %s", fixes, shared)
		}
		got := r.events("a2", model.EventSuspectTest)
		if want := fmt.Sprintf(MainRedDetail, shared, head); !contains(got, want) {
			t.Errorf("a2 suspect events = %v, want %q", got, want)
		}
	})

	t.Run("GH-58_an_unreadable_main_result_queues_as_before_and_logs_why", func(t *testing.T) {
		r, _, _, _ := two(t, &fakeMainTests{err: errors.New("forge down")})
		if got := r.fixTasks(); len(got) != 1 {
			t.Fatalf("fix tasks = %v, want one", got)
		}
		logs := r.logs.String()
		if !strings.Contains(logs, MainUnreadDetail) || !strings.Contains(logs, "forge down") {
			t.Errorf("log lacks %q with the cause:\n%s", MainUnreadDetail, logs)
		}
	})
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// see SCENARIOS GH-58
func TestCIMainTests(t *testing.T) {
	const log = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestShared (0.01s)\n" +
		"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
	head := func(states ...forge.CheckState) forge.BranchHead {
		h := forge.BranchHead{SHA: "h1"}
		for i, s := range states {
			h.Checks = append(h.Checks, forge.Check{Name: fmt.Sprintf("c%d", i), State: s})
		}
		return h
	}
	for _, tc := range []struct {
		name    string
		head    forge.BranchHead
		log     string
		logErr  error
		ciErr   error
		want    MainTest
		wantErr error
	}{
		{name: "GH-58_green_checks_pass_the_test", head: head(forge.CheckSuccess), want: MainTest{Head: "h1", Passed: true}},
		{name: "GH-58_a_red_log_naming_the_test_fails_it", head: head(forge.CheckFailure), log: log,
			want: MainTest{Head: "h1"}},
		{name: "GH-58_a_red_log_naming_other_tests_passes_it", head: head(forge.CheckFailure),
			log:  strings.ReplaceAll(log, "TestShared", "TestOther"),
			want: MainTest{Head: "h1", Passed: true}},
		{name: "GH-58_a_red_log_naming_no_test_is_unknown", head: head(forge.CheckFailure),
			log: "test\tBuild\t2026-12-01T10:00:00Z cannot find package\n", wantErr: ErrMainUnknown},
		{name: "GH-58_a_pending_check_is_unknown", head: head(forge.CheckPending), wantErr: ErrMainUnknown},
		{name: "GH-58_an_unreadable_log_is_an_error", head: head(forge.CheckFailure), logErr: errors.New("gone"),
			wantErr: errors.New("gone")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ci := &fakeBaseCI{answers: []forge.BranchHead{tc.head}, err: tc.ciErr}
			c := CIMainTests{CI: ci, Logs: &fakeBaseLog{log: tc.log, err: tc.logErr}}
			res, err := c.TestsOnMain(t.Context(), config.Project{Name: projAlpha, Base: "main"}, []string{"TestShared"})
			switch {
			case tc.wantErr != nil && (err == nil || !errors.Is(err, tc.wantErr) && !strings.Contains(err.Error(), tc.wantErr.Error())):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			case tc.wantErr == nil && err != nil:
				t.Fatal(err)
			}
			if got := res["TestShared"]; got != tc.want {
				t.Errorf("result = %+v, want %+v", got, tc.want)
			}
		})
	}
}
