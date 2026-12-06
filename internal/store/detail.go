package store

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// storedDetail is the detail of ev as stored: one line cut to model.FieldCap, except a structured gate_verdict record,
// which is kept whole up to model.VerdictCap and refused beyond it, never cut.
func storedDetail(ev model.Event) (string, error) {
	if ev.Type != model.EventGateVerdict || !strings.HasPrefix(ev.Detail, "{") {
		return model.CapField(ev.Detail), nil
	}
	if len(ev.Detail) > model.VerdictCap {
		return "", fmt.Errorf("%w: gate verdict of task %q is %d bytes; the cap is %d, encode it with GateVerdict.Detail",
			ErrInvalid, ev.TaskID, len(ev.Detail), model.VerdictCap)
	}
	return ev.Detail, nil
}
