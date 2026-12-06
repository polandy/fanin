package milestone

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// Retro summarises milestone m for its close: CI runs per PR, fix rounds and blockers (SCENARIOS MS-13).
func (s *Service) Retro(ctx context.Context, m model.Milestone) (string, error) {
	tasks, err := s.st.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return "", err
	}
	p := model.Progress(tasks)
	var (
		ci       []string
		fixes    int
		blockers []string
	)
	for _, t := range tasks {
		if model.MilestoneRole(t) != "" {
			continue
		}
		evs, err := s.st.Events(ctx, t.ID)
		if err != nil {
			return "", err
		}
		gates := 0
		for _, ev := range evs {
			if ev.Type == model.EventGateVerdict {
				gates++
			}
		}
		if t.PR != 0 || gates > 0 {
			ci = append(ci, fmt.Sprintf("%s %d", t.ID, gates))
		}
		runs, err := s.st.Runs(ctx, t.ID)
		if err != nil {
			return "", err
		}
		for _, r := range runs {
			fixes += r.Budget.FixRounds
		}
		qs, err := s.st.TaskQuestions(ctx, t.ID)
		if err != nil {
			return "", err
		}
		if len(qs) > 0 {
			blockers = append(blockers, fmt.Sprintf("%s %d", t.ID, len(qs)))
		}
	}
	return fmt.Sprintf("retro %s: %d of %d tasks done, %d dropped; CI runs per PR: %s; fix rounds: %d, failed "+
		"acceptance rounds: %d; blockers (owner questions): %s", m.ID, p.Done, p.Total, p.Dropped, orNone(ci), fixes,
		m.Rounds, orNone(blockers)), nil
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
