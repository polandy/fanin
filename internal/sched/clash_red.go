package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

const (
	// ClashUnresolved leads the owner question of a clash red that ClashNudges clash nudges did not clear (CH-70).
	ClashUnresolved = "a clash the worker did not resolve after its clash nudges: "
	// clashYieldNote follows the fanin/clash description in a clash nudge without a recorded note.
	clashYieldNote = "; that PR was opened first, so yours yields: renumber your file onto the next free number " +
		"of the series after that PR's (or rename the path), push, and the gate runs again"
)

// clashRed answers a clash red of PR pr: the worker gets the clash in a clash nudge, no fix round is counted and no
// CI log is read; after ClashNudges clash nudges the owner is asked (SCENARIOS CH-70).
func (s *Scheduler) clashRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error {
	note := clashRedNote(res)
	n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeClash)
	if err != nil {
		return err
	}
	if n >= ClashNudges {
		return s.askOwner(ctx, p, run, model.StopOther, fmt.Sprintf("%s#%d %s%s", GateErrorDetail, pr, ClashUnresolved, note))
	}
	return s.nudgeRed(ctx, p, run, prompt.NudgeClash, prompt.Vars{Hint: note}, nil, nil)
}

// clashRedNote is the clash note of a clash red: the fanin/clash description, which names the other PR and the
// path or number, with the rule of which side yields.
func clashRedNote(res gate.Result) string {
	for _, r := range res.Reasons {
		if desc, ok := strings.CutPrefix(r, gate.ClashReason); ok {
			return desc + clashYieldNote
		}
	}
	return strings.Join(res.Reasons, "; ") + clashYieldNote
}
