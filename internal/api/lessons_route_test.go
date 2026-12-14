package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func lessonsEnv(t *testing.T) (*env, int64) {
	t.Helper()
	e := newEnvConfig(t, func(c *Config) { c.Lessons = c.Source.(*store.Store) })
	var id int64
	e.tx(t, func(ctx context.Context, tx *store.Tx) (err error) {
		if id, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint, Rule: "Wrap errors.",
			Bad: "a", Good: "b", Trigger: "errorlint", Check: "make lint", TaskID: "a1", PR: 4}); err != nil {
			return err
		}
		if _, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: projBeta, Cause: model.RedTest, Rule: "Run all.",
			TaskID: "b1", PR: 5}); err != nil {
			return err
		}
		return tx.CountLearn(ctx, projAlpha, model.LearnRejected, 2)
	})
	return e, id
}

// TestLessonsRoutes lists the lessons memory per project with its counts and removes one entry (SCENARIOS RC-13,
// RC-14).
func TestLessonsRoutes(t *testing.T) {
	t.Run("RC-14_the_stats_route_lists_every_project_with_fields_provenance_and_counts", func(t *testing.T) {
		e, _ := lessonsEnv(t)
		var all wire.StatsLessons
		if r := statsGet(t, e, "lessons", url.Values{}, &all); r.StatusCode != http.StatusOK {
			t.Fatalf("GET = %d %s", r.StatusCode, r.Body)
		}
		if len(all.Projects) != 2 || all.Projects[0].Project != projAlpha {
			t.Fatalf("projects = %+v, want alpha and beta", all.Projects)
		}
		a := all.Projects[0]
		if len(a.Entries) != 1 || a.Entries[0].Trigger != "errorlint" || a.Entries[0].Good != "b" ||
			a.Entries[0].TaskID != "a1" || a.Entries[0].PR != 4 || a.Chars == 0 || a.Counts["rejected"] != 2 {
			t.Errorf("alpha = %+v, want its entry with fields, provenance, size and counts", a)
		}
		var one wire.StatsLessons
		statsGet(t, e, "lessons", url.Values{paramProject: {projBeta}}, &one)
		if one.Project != projBeta || len(one.Projects) != 1 || one.Projects[0].Entries[0].Rule != "Run all." {
			t.Errorf("beta answer = %+v, want beta only", one)
		}
	})
	t.Run("RC-13_delete_removes_one_entry", func(t *testing.T) {
		e, id := lessonsEnv(t)
		path := apiPrefix + "lessons/" + projAlpha + "/" + strconv.FormatInt(id, 10)
		if r := e.do(t, http.MethodDelete, path, "", nil); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("DELETE without a token = %d, want 401", r.StatusCode)
		}
		if r := e.do(t, http.MethodDelete, path, ownerToken, nil); r.StatusCode != http.StatusNoContent {
			t.Fatalf("DELETE = %d %s, want 204", r.StatusCode, r.Body)
		}
		if r := e.do(t, http.MethodDelete, path, ownerToken, nil); r.StatusCode != http.StatusNotFound {
			t.Errorf("DELETE again = %d, want 404", r.StatusCode)
		}
		if r := e.do(t, http.MethodDelete, apiPrefix+"lessons/"+projAlpha+"/x", ownerToken, nil); r.StatusCode != http.StatusBadRequest {
			t.Errorf("DELETE of id x = %d, want 400", r.StatusCode)
		}
		list, err := e.st.LearnEntries(context.Background(), projAlpha)
		if err != nil || len(list) != 0 {
			t.Errorf("alpha memory = %v, %v; want empty", list, err)
		}
	})
}

type failingLessons struct{ err error }

func (f failingLessons) LearnEntries(context.Context, string) ([]model.LearnEntry, error) {
	return nil, f.err
}
func (f failingLessons) LearnCounts(context.Context, string) (map[string]model.LearnCounts, error) {
	return nil, f.err
}
func (f failingLessons) DeleteLearnEntry(context.Context, string, int64) error { return f.err }

// TestLessonsRoutesFail: an unreadable store or a missing memory is a 500, never an empty list (SCENARIOS RC-14).
func TestLessonsRoutesFail(t *testing.T) {
	for name, set := range map[string]func(*Config){
		"RC-14_unreadable_store": func(c *Config) { c.Lessons = failingLessons{err: errors.New("disk gone")} },
		"RC-14_no_memory":        func(*Config) {},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnvConfig(t, set)
			if r := statsGet(t, e, "lessons", url.Values{}, nil); r.StatusCode != http.StatusInternalServerError {
				t.Errorf("GET = %d, want 500", r.StatusCode)
			}
			if r := e.do(t, http.MethodDelete, apiPrefix+"lessons/"+projAlpha+"/1", ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
				t.Errorf("DELETE = %d, want 500", r.StatusCode)
			}
		})
	}
	t.Run("RC-14_unreadable_counts", func(t *testing.T) {
		_, err := lessonsView(context.Background(), countsFail{}, "")
		if err == nil {
			t.Error("lessonsView with failing counts = nil error")
		}
	})
}

type countsFail struct{ failingLessons }

func (countsFail) LearnEntries(context.Context, string) ([]model.LearnEntry, error) { return nil, nil }
func (countsFail) LearnCounts(context.Context, string) (map[string]model.LearnCounts, error) {
	return nil, errors.New("counts gone")
}
