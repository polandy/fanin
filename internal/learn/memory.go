package learn

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Equivalence is the least share of shared words (Jaccard) at which two rules of one cause are the same lesson.
const Equivalence = 0.75

// Source is where the lessons of one merged PR come from.
type Source struct {
	Project  string
	Task     model.TaskID
	PR       int
	MergedAt time.Time
}

// Result counts what Learn did with one PR's lessons.
type Result struct {
	Added, Strengthened, Malformed, Rejected, Evicted int
}

// Learn parses the Lessons section of body, screens each entry, strengthens an equivalent entry of the same cause
// or adds a new one with src's provenance, evicts past budget runes and counts every outcome, all in tx. A budget
// of 0 or less keeps no memory; a body without the section changes nothing (SCENARIOS RC-8 to RC-12).
func Learn(ctx context.Context, tx *store.Tx, src Source, body string, budget int) (Result, error) {
	var res Result
	if budget <= 0 {
		return res, nil
	}
	lessons, malformed := Parse(body)
	res.Malformed = malformed
	if len(lessons) > 0 {
		mem, err := tx.LearnEntries(ctx, src.Project)
		if err != nil {
			return res, err
		}
		for _, l := range lessons {
			clean, err := Clean(l)
			if err != nil {
				res.Rejected++
				continue
			}
			if err := learnOne(ctx, tx, src, clean, &mem, &res); err != nil {
				return res, err
			}
		}
		if res.Evicted, err = evict(ctx, tx, src.Project, budget); err != nil {
			return res, err
		}
	}
	for o, n := range map[model.LearnOutcome]int{model.LearnAdded: res.Added, model.LearnStrengthened: res.Strengthened,
		model.LearnMalformed: res.Malformed, model.LearnRejected: res.Rejected, model.LearnEvicted: res.Evicted} {
		if err := tx.CountLearn(ctx, src.Project, o, n); err != nil {
			return res, err
		}
	}
	return res, nil
}

func learnOne(ctx context.Context, tx *store.Tx, src Source, l Lesson, mem *[]model.LearnEntry, res *Result) error {
	e := model.LearnEntry{Project: src.Project, Cause: l.Cause, Rule: l.Rule, Why: l.Why, Bad: l.Bad, Good: l.Good,
		Trigger: l.Trigger, Check: l.Check, TaskID: src.Task, PR: src.PR, MergedAt: src.MergedAt, Hits: 1,
		LastHit: tx.Now()}
	if i := slices.IndexFunc(*mem, func(m model.LearnEntry) bool {
		return m.Cause == e.Cause && Equivalent(m.Rule, e.Rule)
	}); i >= 0 {
		res.Strengthened++
		(*mem)[i].Hits++
		return tx.StrengthenLearnEntry(ctx, src.Project, (*mem)[i].ID, e)
	}
	var err error
	if e.ID, err = tx.AddLearnEntry(ctx, e); err != nil {
		return err
	}
	res.Added++
	*mem = append(*mem, e)
	return nil
}

// evict removes entries of project while the rendered memory is over budget runes: the fewest hits first, then
// the oldest merge, then the lowest id (SCENARIOS RC-11).
func evict(ctx context.Context, tx *store.Tx, project string, budget int) (int, error) {
	mem, err := tx.LearnEntries(ctx, project)
	if err != nil {
		return 0, err
	}
	size := 0
	for _, e := range mem {
		size += Size(e)
	}
	slices.SortStableFunc(mem, EvictOrder)
	n := 0
	for _, e := range mem {
		if size <= budget {
			break
		}
		if err := tx.DeleteLearnEntry(ctx, project, e.ID); err != nil {
			return n, err
		}
		size -= Size(e)
		n++
	}
	return n, nil
}

// EvictOrder sorts the entry to evict first: fewest hits, then oldest merge, then lowest id.
func EvictOrder(a, b model.LearnEntry) int {
	return cmp.Or(cmp.Compare(a.Hits, b.Hits), a.MergedAt.Compare(b.MergedAt), cmp.Compare(a.ID, b.ID))
}

var wordRe = regexp.MustCompile(`[a-z0-9]+`)

// stopWords carry no lesson; negations are kept, as they flip one.
var stopWords = map[string]bool{"a": true, "an": true, "the": true, "to": true, "of": true, "and": true, "or": true,
	"is": true, "are": true, "be": true, "it": true, "its": true, "in": true, "on": true, "for": true, "with": true,
	"you": true, "your": true, "before": true, "after": true, "every": true, "each": true, "always": true,
	"that": true, "this": true, "so": true, "because": true}

// Equivalent reports whether rules a and b say the same: their word sets, without stop words, share at least
// Equivalence of their union (SCENARIOS RC-9).
func Equivalent(a, b string) bool {
	wa, wb := words(a), words(b)
	if len(wa) == 0 || len(wb) == 0 {
		return false
	}
	both := 0
	for w := range wa {
		if wb[w] {
			both++
		}
	}
	return float64(both)/float64(len(wa)+len(wb)-both) >= Equivalence
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if !stopWords[w] {
			out[w] = true
		}
	}
	return out
}
