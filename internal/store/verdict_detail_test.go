package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// TestGH51LongVerdictStored covers SCENARIOS GH-51: a long gate verdict is stored whole.
func TestGH51LongVerdictStored(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "a1")
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("advisory check number %d", i))
	}
	v := model.GateVerdict{Gate: "github", State: model.VerdictRed, PR: 7, Red: names,
		Summary: "RED: review: not ready; advisory, not waited for: " + strings.Join(names, ", "), At: time.Unix(1, 0).UTC()}
	detail, err := v.Detail()
	if err != nil {
		t.Fatal(err)
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: "alpha", TaskID: "a1", Detail: detail})
		return err
	})
	evs, err := s.Events(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	for _, ev := range evs {
		if ev.Type == model.EventGateVerdict {
			stored = ev.Detail
		}
	}
	got, err := model.ParseGateVerdict(stored, v.At)
	if err != nil || got.Summary != v.Summary || len(got.Red) != 40 {
		t.Errorf("stored verdict = %d bytes: %+v, %v; want the whole record", len(stored), got, err)
	}
}
