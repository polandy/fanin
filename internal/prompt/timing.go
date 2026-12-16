package prompt

// RootCauseLabel leads the PR description section a fix of a failing test names its cause in (SCENARIOS QL-40).
const RootCauseLabel = "Root cause:"

// TimingRule is the owner rule every prompt that fixes a failing test carries; the review prompt names it too
// (SCENARIOS QL-40).
const TimingRule = "Timing fixes (owner rule): a failing or timing-dependent test is never fixed by a longer timeout, " +
	"a retry, a sleep (`time.Sleep`, `waitForTimeout`), `test.slow()`, a skip or fixme, or retry config. Give the " +
	"production code a deterministic seam (a completion signal, a settled state, an injected clock) and make the test " +
	"assert on it. The PR description carries a `" + RootCauseLabel + "` section naming the cause, not the symptom: " +
	"not \"the wait timed out\" but what the test waited on and why it was not settled. fanin's gate turns red on a " +
	"diff that only loosens test timing."

const timingPlaceholder = "{{TIMING_RULE}}"
