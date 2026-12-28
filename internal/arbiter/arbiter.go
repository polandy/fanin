// Package arbiter rules on the blockers of a PR whose review does not converge: a fresh headless agent on a
// stronger model, outside the worker slots, reads the task, the diff, the ledger and both positions and rules per
// blocker (SCENARIOS OC-31 to OC-34). It never downgrades a critical blocker and never sets one done.
package arbiter

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// Fence labels the one JSON block of the arbiter's answer.
const Fence = "fanin-arbiter"

// ReadOnlyTools are the claude tool rules of an arbiter run: it reads the repository and its diff, nothing else.
var ReadOnlyTools = []string{"Read", "Grep", "Glob", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)"}

// Authority is how far the arbiter's ruling reaches; the project setting `arbiter`.
type Authority string

// The authorities.
const (
	// AuthorityRecommend passes the ruling to the owner as a recommendation; it is the default.
	AuthorityRecommend Authority = "recommend"
	// AuthorityDecide lets the arbiter downgrade non-critical blockers to follow-up tasks, logged.
	AuthorityDecide Authority = "decide"
)

// AllAuthorities lists every Authority.
var AllAuthorities = []Authority{AuthorityRecommend, AuthorityDecide}

// The errors of a ruling; each is an error, never a verdict.
var (
	// ErrUnknownAuthority is an `arbiter` value that is neither recommend nor decide.
	ErrUnknownAuthority = errors.New("arbiter: unknown authority")
	// ErrUnreadable is an answer without a readable ruling block.
	ErrUnreadable = errors.New("arbiter: unreadable ruling")
	// ErrUnruled is an open blocking blocker the ruling does not rule on.
	ErrUnruled = errors.New("arbiter: blocker without a ruling")
	// ErrUnknownBlocker is a ruling on an ID the ledger does not hold.
	ErrUnknownBlocker = errors.New("arbiter: ruling on an unknown blocker")
	// ErrCriticalDowngrade is a ruling that downgrades a critical blocker or one fanind raised itself.
	ErrCriticalDowngrade = errors.New("arbiter: critical blocker downgraded")
	// ErrNoAcceptance is a confirmed ruling without an acceptance test.
	ErrNoAcceptance = errors.New("arbiter: confirmed ruling without an acceptance test")
)

// ParseAuthority reads the `arbiter` setting; empty is AuthorityRecommend.
func ParseAuthority(s string) (Authority, error) {
	if s == "" {
		return AuthorityRecommend, nil
	}
	a := Authority(s)
	if !slices.Contains(AllAuthorities, a) {
		return "", fmt.Errorf("%w: arbiter %q; use recommend or decide", ErrUnknownAuthority, s)
	}
	return a, nil
}

// Verdict is the arbiter's ruling on one blocker.
type Verdict string

// The verdicts.
const (
	// VerdictConfirmed keeps the blocker, with a precise acceptance test.
	VerdictConfirmed Verdict = "confirmed"
	// VerdictDowngraded rates the blocker a follow-up that does not block the merge.
	VerdictDowngraded Verdict = "downgraded"
	// VerdictOwnerDecision hands the blocker to the owner.
	VerdictOwnerDecision Verdict = "owner-decision"
)

// AllVerdicts lists every Verdict.
var AllVerdicts = []Verdict{VerdictConfirmed, VerdictDowngraded, VerdictOwnerDecision}

// Ruling is the arbiter's ruling on one blocker.
type Ruling struct {
	ID      string  `json:"id"`
	Verdict Verdict `json:"verdict"`
	// Acceptance is the precise test a confirmed blocker is done by.
	Acceptance string `json:"acceptance,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Result is the arbiter's answer: a ruling per blocker and whether the open parts are independent of each other.
type Result struct {
	Rulings     []Ruling `json:"rulings"`
	Independent bool     `json:"independent,omitempty"`
}

// Input is what the arbiter reads besides the repository.
type Input struct {
	// Task is the task's prompt or title.
	Task string
	// Base is the branch the PR aims at; the diff is origin/<Base>...<Head>.
	Base string
	// Head is the PR's branch; empty reads the working directory's HEAD.
	Head   string
	Ledger []model.Blocker
	// Claim is the worker's last report, which carries its position per blocker.
	Claim string
}

// noImpact is how the prompt shows a blocker without a kind of the blocking rule.
const noImpact = "none"

// Prompt builds the arbiter's prompt.
func Prompt(in Input) string {
	var b strings.Builder
	b.WriteString("You are the arbiter of a pull request whose review does not converge. You are independent of the " +
		"worker and of the reviewer. Read the task, the diff and both positions, then rule on every open blocker.\n\n")
	b.WriteString("## Task\n" + in.Task + "\n\n")
	fmt.Fprintf(&b, "## Diff\nRun `git diff origin/%s...%s` in the working directory and read what you need.\n\n", in.Base,
		cmp.Or(in.Head, "HEAD"))
	b.WriteString("## Blocker ledger (the reviewer's position)\n")
	for _, bl := range in.Ledger {
		impact := bl.Impact
		if !impact.Blocks() {
			impact = noImpact
		}
		fmt.Fprintf(&b, "- %s [%s, %s, impact %s]: %s (evidence: %s; done when: %s)\n", bl.ID, bl.Class, bl.Status,
			impact, bl.Summary, bl.Evidence, bl.Acceptance)
	}
	b.WriteString("\n## The worker's report (the worker's position)\n" + strings.TrimSpace(in.Claim) + "\n\n")
	b.WriteString("## Rules\n" +
		"- Rule per open blocker: `confirmed` (it stands; give a precise acceptance test), `downgraded` (real but " +
		"outside this PR, so a follow-up) or `owner-decision` (a choice only the owner can make; say what it is).\n" +
		"- Judge by the blocking rule below: confirm what it calls blocking, and downgrade what it calls minor.\n" +
		"- A downgraded blocker becomes a task only when the ledger names its impact as " + followUpImpacts() + "; any " +
		"other is dropped, so confirm it when it is a real defect that must be fixed.\n" +
		"- You never downgrade a critical blocker or one whose id starts with `" + ledger.OwnPrefix + "` (fanind " +
		"raised it itself), and you never declare the PR ready.\n" +
		"- Set `independent` to true only when the open blockers can be fixed in separate PRs without each other.\n\n" +
		prompt.BlockingRule + "\n\n")
	fmt.Fprintf(&b, "## Answer\nEnd with one block:\n```%s\n"+
		`{"independent": false, "rulings": [{"id": "B1", "verdict": "confirmed", "acceptance": "TestX passes", "reason": "..."}]}`+
		"\n```\n", Fence)
	return b.String()
}

// followUpImpacts names the impacts that turn a downgraded blocker into a task.
func followUpImpacts() string {
	var names []string
	for _, i := range model.AllBlockerImpacts {
		names = append(names, string(i))
	}
	return strings.Join(names, ", ")
}

// Parse reads the ruling block of an answer; no block, bad JSON or an unknown verdict is ErrUnreadable.
func Parse(text string) (Result, error) {
	open := "```" + Fence
	i := strings.Index(text, open)
	if i < 0 {
		return Result{}, fmt.Errorf("%w: no %q block in the answer; ask again", ErrUnreadable, Fence)
	}
	rest := text[i+len(open):]
	j := strings.Index(rest, "```")
	if j < 0 {
		return Result{}, fmt.Errorf("%w: the %q block is not closed; ask again", ErrUnreadable, Fence)
	}
	var r Result
	if err := json.Unmarshal([]byte(rest[:j]), &r); err != nil {
		return Result{}, fmt.Errorf("%w: the %q block is not valid JSON (%w); ask again", ErrUnreadable, Fence, err)
	}
	for _, ru := range r.Rulings {
		if !slices.Contains(AllVerdicts, ru.Verdict) {
			return Result{}, fmt.Errorf("%w: verdict %q of blocker %s; use confirmed, downgraded or owner-decision",
				ErrUnreadable, ru.Verdict, ru.ID)
		}
	}
	return r, nil
}

// Check holds r to the ledger: every open blocking blocker is ruled once, no ID is unknown, a confirmed ruling
// names its acceptance test and no critical blocker or one fanind raised itself is downgraded.
func Check(r Result, list []model.Blocker) error {
	byID := make(map[string]model.Blocker, len(list))
	for _, b := range list {
		byID[b.ID] = b
	}
	ruled := make(map[string]bool, len(r.Rulings))
	for _, ru := range r.Rulings {
		b, ok := byID[ru.ID]
		switch {
		case !ok:
			return fmt.Errorf("%w: %q; rule only the ledger's blockers", ErrUnknownBlocker, ru.ID)
		case ruled[ru.ID]:
			return fmt.Errorf("%w: blocker %s is ruled twice", ErrUnreadable, ru.ID)
		case ledger.Pinned(b) && ru.Verdict == VerdictDowngraded:
			return fmt.Errorf("%w: %s; a critical blocker or one fanind raised itself is confirmed or goes to "+
				"the owner", ErrCriticalDowngrade, ru.ID)
		case ru.Verdict == VerdictConfirmed && strings.TrimSpace(ru.Acceptance) == "":
			return fmt.Errorf("%w: %s; name the test that proves it fixed", ErrNoAcceptance, ru.ID)
		}
		ruled[ru.ID] = true
	}
	for _, b := range list {
		if b.Open() && b.Class.Blocking() && !ruled[b.ID] {
			return fmt.Errorf("%w: %s; rule every open blocker", ErrUnruled, b.ID)
		}
	}
	return nil
}

// Applied is a ruling applied to a ledger under an authority.
type Applied struct {
	// Ledger is the ledger with the confirmed acceptance tests and, under decide, the downgrades.
	Ledger []model.Blocker
	// Downgraded are the blockers turned into follow-ups; each with a valid impact becomes a task. Only under AuthorityDecide.
	Downgraded []model.Blocker
	// Ask are the rulings the owner decides: an owner-decision, and under recommend a downgrade as a recommendation.
	Ask []Ruling
}

// Apply applies r to list and returns a new ledger; list itself is not changed. A ruling never sets a blocker
// done and never downgrades a critical one or one fanind raised itself (ledger.Pinned).
func Apply(a Authority, list []model.Blocker, r Result) Applied {
	out := Applied{Ledger: slices.Clone(list)}
	for _, ru := range r.Rulings {
		i := slices.IndexFunc(out.Ledger, func(b model.Blocker) bool { return b.ID == ru.ID })
		if i < 0 {
			continue
		}
		b := &out.Ledger[i]
		switch ru.Verdict {
		case VerdictConfirmed:
			if ru.Acceptance != "" {
				b.Acceptance = ru.Acceptance
			}
		case VerdictDowngraded:
			switch {
			case ledger.Pinned(*b):
			case a == AuthorityDecide:
				b.Class = model.BlockerFollowUp
				out.Downgraded = append(out.Downgraded, *b)
			default:
				out.Ask = append(out.Ask, ru)
			}
		case VerdictOwnerDecision:
			out.Ask = append(out.Ask, ru)
		}
	}
	return out
}

// disputeLine matches a worker's answer line `<id>: disputed: <reason>`.
var disputeLine = regexp.MustCompile(`(?m)^\s*([^\s:]+):\s*disputed\b`)

// Disputed returns the IDs of the open blocking blockers of ledger that claim disputes, in ledger order.
func Disputed(claim string, ledger []model.Blocker) []string {
	named := map[string]bool{}
	for _, m := range disputeLine.FindAllStringSubmatch(claim, -1) {
		named[m[1]] = true
	}
	var ids []string
	for _, b := range ledger {
		if named[b.ID] && b.Open() && b.Class.Blocking() {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

// Rung is the next step of the escalation ladder after a ruling.
type Rung string

// The rungs after the arbiter.
const (
	// RungFreshWorker hands the task to a fresh worker with the ledger, on the bigger model where there is one.
	RungFreshWorker Rung = "fresh-worker"
	// RungSplit moves the open blockers with a valid impact, the first excepted, into follow-up tasks, then hands to a fresh worker.
	RungSplit Rung = "split"
	// RungPark parks the PR and asks the owner with the concrete point and a recommendation.
	RungPark Rung = "park"
)

// State is what the ladder reads after a ruling.
type State struct {
	// Rulings counts the arbiter's rulings on the task, this one included.
	Rulings int
	// Independent is the arbiter's rating of the open parts, false when no part has the impact a follow-up task needs.
	Independent  bool
	OpenBlocking int
	// RunsLeft says the task may start another run (max_runs_per_task).
	RunsLeft bool
}

// Next is the rung after the s.Rulings-th ruling: a fresh worker, then a split of independent parts, then park.
func Next(s State) Rung {
	switch {
	case s.Rulings == 1 && s.RunsLeft:
		return RungFreshWorker
	case s.Rulings == 2 && s.Independent && s.OpenBlocking >= 2 && s.RunsLeft:
		return RungSplit
	}
	return RungPark
}

// Config is one arbiter run's settings.
type Config struct {
	Model   string
	Timeout time.Duration
}

// Arbiter runs the arbiter agent through a headless runtime.
type Arbiter struct{ rt *headless.Runtime }

// New returns an Arbiter.
func New(rt *headless.Runtime) *Arbiter { return &Arbiter{rt: rt} }

// Rule runs one arbiter agent read-only in dir and returns its checked ruling; an answer that does not check is
// an error, never a verdict.
func (a *Arbiter) Rule(ctx context.Context, cfg Config, dir string, in Input) (Result, headless.Usage, error) {
	res, err := a.rt.Run(ctx, headless.Spec{Model: cfg.Model, Prompt: Prompt(in), Dir: dir, AllowedTools: ReadOnlyTools,
		Timeout: cfg.Timeout})
	if err != nil {
		return Result{}, headless.Usage{}, fmt.Errorf("arbiter: run on %s in %s: %w", cfg.Model, dir, err)
	}
	r, err := Parse(res.Output)
	if err != nil {
		return Result{}, res.Usage, err
	}
	if err := Check(r, in.Ledger); err != nil {
		return Result{}, res.Usage, err
	}
	return r, res.Usage, nil
}
