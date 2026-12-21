package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/prompt"
)

// promptExtras sets the project's lessons, shared paths and, with reserve_numbers, its numbered series on vars
// (QL-28, SC-36, CH-52).
func (s *Scheduler) promptExtras(ctx context.Context, p config.Project, vars *prompt.Vars) error {
	var err error
	if vars.Lessons, err = s.lessons(ctx, p); err != nil {
		return err
	}
	vars.Shared = p.ScopeSharedPaths
	if !p.ReserveNumbers {
		return nil
	}
	series, err := clashSeries(p)
	if err != nil {
		return err
	}
	for _, sr := range series {
		vars.Series = append(vars.Series, sr.Pattern())
	}
	return nil
}
