package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verifyinit"
)

const verifyInitTaskID = "alpha-1"

// fakeVerifyInit records its calls and answers with task or err.
type fakeVerifyInit struct {
	project, app string
	task         model.Task
	err          error
}

func (f *fakeVerifyInit) Init(_ context.Context, project, app string) (model.Task, error) {
	f.project, f.app = project, app
	return f.task, f.err
}

func verifyInitClient(t *testing.T, vi VerifyInit) *client.Client {
	t.Helper()
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: storetest.Open(t, clock.NewManual(t0)), OwnerToken: ownerToken, Clock: clock.NewManual(t0),
		Registry: reg, Projects: fixed(configured), VerifyInit: vi})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil)
}

// see SCENARIOS VF-23: the route answers 201 with the task and maps each refusal to its status.
func TestVF23VerifyInitRoute(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		f := &fakeVerifyInit{task: model.Task{ID: verifyInitTaskID, Project: projAlpha, State: model.TaskQueued}}
		got, err := verifyInitClient(t, f).VerifyInit(context.Background(), projAlpha, "web")
		if err != nil || got.ID != verifyInitTaskID || f.project != projAlpha || f.app != "web" {
			t.Fatalf("got %+v, %v; service saw %q/%q", got, err, f.project, f.app)
		}
	})
	t.Run("refusal is a conflict", func(t *testing.T) {
		f := &fakeVerifyInit{err: fmt.Errorf("%w: fix it", verifyinit.ErrSkillExists)}
		_, err := verifyInitClient(t, f).VerifyInit(context.Background(), projAlpha, "")
		wantAPIError(t, err, 409, wire.CodeConflict)
	})
	t.Run("unknown project", func(t *testing.T) {
		f := &fakeVerifyInit{}
		_, err := verifyInitClient(t, f).VerifyInit(context.Background(), "nope", "")
		wantAPIError(t, err, 404, wire.CodeNotFound)
	})
	t.Run("no service wired", func(t *testing.T) {
		_, err := verifyInitClient(t, nil).VerifyInit(context.Background(), projAlpha, "")
		wantAPIError(t, err, 500, wire.CodeInternal)
	})
}
