package api

import (
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// stackOf is the active stack relation of task id; nil when it has none (SCENARIOS CH-89).
func stackOf(f snapFacts, id model.TaskID) *wire.Stack {
	st, ok := f.stacks[id]
	if !ok {
		return nil
	}
	return &wire.Stack{On: string(st.On), PR: st.PR, Synced: st.Synced, Behind: st.Behind(), Text: st.Text()}
}
