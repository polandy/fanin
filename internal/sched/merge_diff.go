package sched

import "context"

// withDiffLines sets the lines of the merged PR on j for the merged event; unset when the forge cannot say. An
// unreadable diff never holds the merge back (SCENARIOS SF-50).
func (s *Scheduler) withDiffLines(ctx context.Context, j mergeJob) mergeJob {
	r, ok := s.d.PRs.(PRDiffSizes)
	if !ok || j.pr <= 0 {
		return j
	}
	n, err := r.PRDiffLines(ctx, j.p, j.pr)
	if err != nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx, "sched: merged diff size unreadable; not recorded",
			"pr", j.ref(), "err", err)
		return j
	}
	j.diffLines, j.diffKnown = n, true
	return j
}
