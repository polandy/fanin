package api

import (
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// streamInfo names the stream's heartbeat, its event types and those that change the snapshot (SCENARIOS AC-19).
func streamInfo() wire.Stream {
	out := wire.Stream{HeartbeatMS: KeepAliveEvery.Milliseconds(), HeartbeatEvent: wire.HeartbeatType,
		EventTypes: make([]string, 0, len(model.AllEventTypes)), RefreshTypes: make([]string, 0, len(model.AllEventTypes))}
	for _, t := range model.AllEventTypes {
		out.EventTypes = append(out.EventTypes, string(t))
		if !slices.Contains(QuietEventTypes, t) {
			out.RefreshTypes = append(out.RefreshTypes, string(t))
		}
	}
	return out
}

// fixLaneOf is the oldest open lane task of project p, with the reason it cannot start while a fix_blocked is newer
// than its last fix_admitted.
func fixLaneOf(f snapFacts, p string) *wire.FixLane {
	var head *model.Task
	for i, t := range f.tasks {
		if t.Project == p && t.FixLane && !t.State.Terminal() && (head == nil || t.FixLaneSeq < head.FixLaneSeq) {
			head = &f.tasks[i]
		}
	}
	if head == nil {
		return nil
	}
	out := &wire.FixLane{Task: string(head.ID), Target: head.Title, Since: head.CreatedAt}
	if b, ok := f.fixBlocked[head.ID]; ok && b.Seq > f.fixAdmitted[head.ID].Seq {
		out.BlockedReason = b.Attrs[model.AttrReason]
	}
	return out
}
