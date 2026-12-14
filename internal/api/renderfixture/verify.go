package renderfixture

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verifyview"
)

// verifyViews is the fixture's verify read side: no project has a verify run, so a project and a task are unconfigured
// and a feature is unknown.
type verifyViews struct{}

func (verifyViews) Project(context.Context, string) (wire.VerifyProject, error) {
	return wire.VerifyProject{Message: "the fixture has no verify_run block"}, nil
}

func (verifyViews) Task(_ context.Context, id model.TaskID) (wire.VerifyTask, error) {
	return wire.VerifyTask{TaskID: string(id), Message: "the fixture has no verify_run block"}, nil
}

func (verifyViews) History(_ context.Context, _, feature string, _ int) (wire.VerifyHistory, error) {
	return wire.VerifyHistory{}, fmt.Errorf("%w %q", verifyview.ErrNoFeature, feature)
}

func (verifyViews) Summary(context.Context, string) (*wire.BoardVerify, error) { return nil, nil }
