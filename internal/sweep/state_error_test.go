package sweep

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

type oneTaskSource struct{}

func (oneTaskSource) ProjectTasks(context.Context, string) ([]model.Task, error) {
	return []model.Task{{ID: "t1"}}, nil
}

func (oneTaskSource) Runs(context.Context, model.TaskID) ([]model.Run, error) {
	return []model.Run{{ID: "r1"}}, nil
}

func TestStateFromStoreFailsClosedOnAnUnreadableResolver(t *testing.T) {
	errBoom := errors.New("store gone")
	of := func(context.Context, config.Project, model.Task, string) (string, bool, error) {
		return "", false, errBoom
	}
	_, _, err := StateFromStore(oneTaskSource{}, of)(t.Context(), config.Project{Name: testProject}, "/x")
	if !errors.Is(err, errBoom) {
		t.Fatalf("StateOf = %v, want the resolver error", err)
	}
}
