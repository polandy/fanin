package api

import (
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/selfdeploy"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// TestAW75TheWaitMatchesTheDaemon covers SCENARIOS AW-75: the worker's fanin waits for the code fanind answers while
// it drains, and for as long as a deploy may keep it in drain.
func TestAW75TheWaitMatchesTheDaemon(t *testing.T) {
	if faninmcp.CodeDraining != wire.CodeDraining {
		t.Errorf("faninmcp.CodeDraining = %q, want wire.CodeDraining %q", faninmcp.CodeDraining, wire.CodeDraining)
	}
	if faninmcp.DrainBudget != selfdeploy.DrainLimit {
		t.Errorf("faninmcp.DrainBudget = %v, want selfdeploy.DrainLimit %v", faninmcp.DrainBudget, selfdeploy.DrainLimit)
	}
}
