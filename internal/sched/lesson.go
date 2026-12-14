package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/lesson"
)

// lessons is the lessons block of a worker prompt of p: its hot prose lessons as a sweep now leaves them; "" for a
// project without quality (SCENARIOS QL-28).
func (s *Scheduler) lessons(ctx context.Context, p config.Project) (string, error) {
	if p.Quality == nil {
		return "", nil
	}
	list, err := s.d.Store.Lessons(ctx, p.Name, false)
	if err != nil {
		return "", err
	}
	hot, _ := lesson.Sweep(list, s.d.Clock.Now(), lesson.PolicyOf(*p.Quality))
	return lesson.Render(hot), nil
}
