package store

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// checkEvent refuses an event with unreadable states or a structured gate verdict over model.VerdictCap, which is
// never cut.
func checkEvent(ev model.Event) error {
	if err := checkEventStates(ev); err != nil {
		return err
	}
	if isVerdictRecord(ev) && len(ev.Detail) > model.VerdictCap {
		return fmt.Errorf("%w: gate verdict of task %q is %d bytes; the cap is %d, encode it with GateVerdict.Detail",
			ErrInvalid, ev.TaskID, len(ev.Detail), model.VerdictCap)
	}
	return nil
}

// storedDetail is the detail of ev as stored: one line cut to model.FieldCap, except an old structured gate_verdict
// record, which is kept whole, and a gate_verdict summary, which is cut to model.VerdictCap.
func storedDetail(ev model.Event) string {
	if isVerdictRecord(ev) {
		return ev.Detail
	}
	if ev.Type == model.EventGateVerdict {
		return model.CapText(ev.Detail, model.VerdictCap)
	}
	return model.CapField(ev.Detail)
}

func isVerdictRecord(ev model.Event) bool {
	return ev.Type == model.EventGateVerdict && strings.HasPrefix(ev.Detail, "{")
}
