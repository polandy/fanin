package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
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

// retroLessons is the quality block of m's project and one retro hit per rule that review findings named on two or
// more of m's tasks; a nil block when the project has none (SCENARIOS QL-30).
func (s *Service) retroLessons(ctx context.Context, m model.Milestone) (*config.Quality, []model.LessonHit, error) {
	p, ok := s.cfg.Current().Project(m.Project)
	if !ok || p.Quality == nil {
		return nil, nil, nil
	}
	tasks, err := s.st.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]int{}
	layers := map[string]model.Layer{}
	for _, t := range tasks {
		evs, err := s.st.Events(ctx, t.ID)
		if err != nil {
			return nil, nil, err
		}
		rules := map[string]bool{}
		for _, ev := range evs {
			if ev.Type != model.EventReviewFinding {
				continue
			}
			var f model.Finding
			if err := json.Unmarshal([]byte(ev.Detail), &f); err != nil {
				return nil, nil, fmt.Errorf("milestone: read finding event %d of %s: %w", ev.Seq, t.ID, err)
			}
			rules[f.Rule], layers[f.Rule] = true, f.Layer
		}
		for r := range rules {
			seen[r]++
		}
	}
	var hits []model.LessonHit
	for _, r := range slices.Sorted(maps.Keys(seen)) {
		if seen[r] >= retroRecurs {
			hits = append(hits, model.LessonHit{Rule: r, Layer: layers[r], Source: model.LessonSourceRetro + string(m.ID)})
		}
	}
	return p.Quality, hits, nil
}

// retroRecurs is how many tasks of a milestone must name a rule for the retro to hit it.
const retroRecurs = 2
