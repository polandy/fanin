package gate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// StoppedHeads is the stopped CI of a PR's heads, one for each head: a push back to an earlier head finds its stop
// again (SCENARIOS GH-124).
type StoppedHeads []StoppedCI

// Of is the stop of head; the zero value for a head fanind never stopped.
func (s StoppedHeads) Of(head string) StoppedCI {
	if i := slices.IndexFunc(s, func(c StoppedCI) bool { return c.Head == head }); i >= 0 {
		return s[i]
	}
	return StoppedCI{}
}

// Hold is StoppedCI.Hold with the stop of head.
func (s StoppedHeads) Hold(head string, checks []forge.Check) []forge.Check {
	return s.Of(head).Hold(head, checks)
}

// StoppedCI is the workflow runs fanind cancelled on a head its review sent back (SCENARIOS GH-123). The zero value
// stopped none.
type StoppedCI struct {
	Head string
	// All are the runs fanind set out to cancel at At; until Answered the head is not green, whatever became of them.
	All []forge.RunAttempt
	// Runs are those of All whose cancel the forge accepted (GH-124).
	Runs []forge.RunAttempt
	At   time.Time
	// Answered is set once every run of All was read as ended and those that only the cancel ended, Rerun, were started
	// again. Lost are the runs that ended cancelled and were not: they turn the head red.
	Answered    bool
	Rerun, Lost []int64
	// Ended is when the last stopped attempt of Rerun ended by the forge's clock.
	Ended time.Time
}

// awaitsRerun reports whether fanind stopped runs on head that it has not answered with a rerun yet.
func (s StoppedCI) awaitsRerun(head string) bool {
	return s.Head != "" && s.Head == head && !s.Answered
}

// Hold returns the latest checks of head with every one that fanind's own cancel left turned into a pending check.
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

// heldNames are the names of the checks of head that Hold turns into pending ones.
func (s StoppedCI) heldNames(head string, checks []forge.Check) []string {
	if s.Head == "" || s.Head != head {
		return nil
	}
	var names []string
	for _, c := range checks {
		if s.left(c) {
			names = append(names, c.Name)
		}
	}
	return names
}

// left reports whether the ended check c comes from fanind's cancel. Before the rerun that is a job that ended
// cancelled or failed after the stop (SCENARIOS GH-124); after it, every check of a rerun run not proven to have
// started after the old attempt. A check run named like a status of fanind's own never is: it stays red (GH-114).
func (s StoppedCI) left(c forge.Check) bool {
	switch {
	case c.State == forge.CheckPending, c.CheckRun && strings.HasPrefix(c.Name, OwnPrefix):
		return false
	case s.Answered:
		return slices.Contains(s.Rerun, c.RunID) && !c.StartedAt.After(s.Ended)
	case !slices.ContainsFunc(s.Runs, func(r forge.RunAttempt) bool { return r.ID == c.RunID }):
		return false
	}
	return (c.State == forge.CheckCancelled || c.State == forge.CheckFailure) && c.UpdatedAt.After(s.At)
}

// heldCI is the latest checks of ci on head as the gate judges them, and those that are advisory: one that Hold keeps
// waiting never is (SCENARIOS GH-123).
func (t Target) heldCI(head string, ci []forge.Check) (checks []forge.Check, adv []string) {
	latest := forge.LatestPerCheck(ci)
	held := t.Stopped.Of(head).heldNames(head, latest)
	checks = slices.DeleteFunc(t.Stopped.Hold(head, latest), func(c forge.Check) bool { return setAside(t.FullChecks, c) })
	adv = slices.DeleteFunc(advisory(checks, t.Required), func(n string) bool { return slices.Contains(held, n) })
	return checks, adv
}

// LostNote ends the reason of a head whose stopped run ended cancelled and is not run again (SCENARIOS GH-124).
const LostNote = " and is not run again; a new commit starts it"

// awaitStopped holds back a res that is not RED while runs fanind stopped on head wait for their answer, and turns it
// RED for a Lost one: skipped jobs of a cancelled run read as passed. A red check fanind did not cause is never rerun.
func (t Target) awaitStopped(res Result, head string) Result {
	if res.Verdict == Red {
		return res
	}
	stop := t.Stopped.Of(head)
	if len(stop.Lost) > 0 {
		lost := red(CauseCI, fmt.Sprintf("failed: CI run %s ended cancelled%s", joinIDs(stop.Lost), LostNote))
		lost.Head = head
		return lost.keepFull(res)
	}
	if !stop.awaitsRerun(head) || res.Wait == WaitRerun {
		return res
	}
	wait := pending(WaitStopped)
	wait.Head, wait.Pending = head, res.Pending
	return wait.keepFull(res)
}

// joinIDs lists run ids for a reason.
func joinIDs(ids []int64) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(out, ", ")
}
