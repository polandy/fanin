package gate

import (
	"slices"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// StoppedCI is the workflow runs fanind cancelled on a head its review sent back (SCENARIOS GH-123). The zero value
// stopped none.
type StoppedCI struct {
	Head string
	// Runs are the ids fanind set out to cancel at At.
	Runs []int64
	At   time.Time
	// Answered is set once every run ended and the cancelled ones, Rerun, were started again at RerunAt.
	Answered bool
	Rerun    []int64
	RerunAt  time.Time
}

// awaitsRerun reports whether fanind stopped runs on head that it has not answered with a rerun yet.
func (s StoppedCI) awaitsRerun(head string) bool {
	return s.Head != "" && s.Head == head && len(s.Runs) > 0 && !s.Answered
}

// Hold returns the latest checks of head with every red that fanind's own cancel left turned into a pending check.
func (s StoppedCI) Hold(head string, checks []forge.Check) []forge.Check {
	if s.Head == "" || s.Head != head {
		return checks
	}
	out := slices.Clone(checks)
	for i, c := range out {
		if s.left(c) {
			out[i].State = forge.CheckPending
		}
	}
	return out
}

// left reports whether red check c comes from fanind's cancel: a cancelled job, or one that failed after the cancel
// because the jobs it needs were cancelled. After the rerun only what ended before it still does.
func (s StoppedCI) left(c forge.Check) bool {
	switch {
	case c.State != forge.CheckCancelled && c.State != forge.CheckFailure:
		return false
	case s.Answered:
		return slices.Contains(s.Rerun, c.RunID) && !c.UpdatedAt.After(s.RerunAt)
	}
	return slices.Contains(s.Runs, c.RunID) && (c.State == forge.CheckCancelled || c.UpdatedAt.After(s.At))
}

// awaitStopped holds back a res that is not RED while runs fanind stopped on head wait for their rerun: skipped jobs
// of a cancelled run read as passed. A red check fanind did not cause is never rerun.
func (t Target) awaitStopped(res Result, head string) Result {
	if !t.Stopped.awaitsRerun(head) || res.Verdict == Red || res.Wait == WaitRerun {
		return res
	}
	wait := pending(WaitStopped)
	wait.Head, wait.Pending = head, res.Pending
	return wait.keepFull(res)
}
