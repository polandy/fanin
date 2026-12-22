package runtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// ErrNoScreen is returned when a runtime cannot read a run's screen for the live view.
var ErrNoScreen = errors.New("runtime: no screen read")

// ScreenReader reads a started run's current screen as text, with the read its Observe probes take (SCENARIOS AC-20).
type ScreenReader interface {
	Screen(ctx context.Context, h RunHandle) (string, error)
}

// localHost is the host name of the host fanind runs on.
const localHost = "local"

// Machine is the machine a terminal call names for host; "" for the local host.
func Machine(host string) string {
	if host == localHost {
		return ""
	}
	return host
}

// HandleOf is the runtime handle of run's stored worker.
func HandleOf(project string, run model.Run) RunHandle {
	return RunHandle{TaskID: run.TaskID, RunID: run.ID, Project: project, Host: Machine(run.Worker.Host),
		Agent: run.Worker.Agent, Workspace: run.Worker.Workspace, Tab: run.Worker.Tab, Pane: run.Worker.Pane,
		Runtime: run.Worker.Runtime}
}

// ScreenOf reads h's screen through rt; a runtime without a screen read is ErrNoScreen.
func ScreenOf(ctx context.Context, rt WorkerRuntime, h RunHandle) (string, error) {
	sr, ok := rt.(ScreenReader)
	if !ok {
		return "", fmt.Errorf("%w: runtime %T of pane %q reads no screen", ErrNoScreen, rt, h.Pane)
	}
	return sr.Screen(ctx, h)
}

// Screen reads the screen through the handle's runtime.
func (s Switch) Screen(ctx context.Context, h RunHandle) (string, error) {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return "", err
	}
	return ScreenOf(ctx, rt, h)
}
