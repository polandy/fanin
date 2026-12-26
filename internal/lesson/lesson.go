// Package lesson keeps a project's lessons hot or cold, renders the hot ones into worker prompts and turns the
// ones a check can hold into check tasks (SCENARIOS QL-25 to QL-30).
package lesson

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Heading leads the lessons block of a worker prompt.
const Heading = "Lessons from past reviews of this project (most-hit first; follow them):"

// ProposalTitle leads the title of the check task an enforceable lesson opens.
const ProposalTitle = "check: enforce "

const week = 7 * 24 * time.Hour

// Policy is how long a lesson stays hot without a hit and how many bytes the prompt block may take.
type Policy struct {
	Decay  time.Duration
	Budget int
}

// PolicyOf reads the policy of a project's quality block.
func PolicyOf(q config.Quality) Policy {
	return Policy{Decay: time.Duration(q.LessonDecayWeeks) * week, Budget: q.LessonBudgetBytes}
}

// Order sorts list by hits, then last hit (newer first), then rule (SCENARIOS QL-27).
func Order(list []model.Lesson) {
	slices.SortStableFunc(list, func(a, b model.Lesson) int {
		if c := cmp.Compare(b.Hits, a.Hits); c != 0 {
			return c
		}
		if c := b.LastHit.Compare(a.LastHit); c != 0 {
			return c
		}
		return cmp.Compare(a.Rule, b.Rule)
	})
}

// Sweep splits the hot lessons in list into those that stay hot, in Order, and those that move to the archive: a
// lesson whose last hit is p.Decay old or older, and the first prose lesson whose line would take the rendered
// block past p.Budget with every prose lesson after it (SCENARIOS QL-26, QL-27).
func Sweep(list []model.Lesson, now time.Time, p Policy) (hot, archive []model.Lesson) {
	sorted := slices.Clone(list)
	Order(sorted)
	size, full := len(Heading)+1, false
	for _, l := range sorted {
		switch {
		case now.Sub(l.LastHit) >= p.Decay:
			archive = append(archive, l)
		case l.Enforceable():
			hot = append(hot, l)
		case full || size+len(line(l)) > p.Budget:
			full = true
			archive = append(archive, l)
		default:
			size += len(line(l))
			hot = append(hot, l)
		}
	}
	return hot, archive
}

// Render is the prompt block of the prose lessons in list, in the given order; "" when there is none
// (SCENARIOS QL-28).
func Render(list []model.Lesson) string {
	var b strings.Builder
	for _, l := range list {
		if !l.Enforceable() {
			b.WriteString(line(l))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return Heading + "\n" + b.String()
}

func line(l model.Lesson) string {
	unit := "hits"
	if l.Hits == 1 {
		unit = "hit"
	}
	text := strings.Join(strings.Fields(l.Text), " ")
	return fmt.Sprintf("- %s (rule %s, %d %s, last %s)\n", text, l.Rule, l.Hits, unit, l.LastHit.Format(time.DateOnly))
}

// Record hits each lesson of hits in tx, moves what Sweep archives to the archive and opens the check tasks that
// are due, at most q.AutoTaskLimit open at once, judged after window (SCENARIOS QL-25, QL-26, QL-29, QL-42).
func Record(ctx context.Context, tx *store.Tx, project string, q config.Quality, window time.Duration,
	hits []model.LessonHit) error {
	if len(hits) == 0 {
		return nil
	}
	for _, h := range hits {
		h.Project = project
		if err := tx.HitLesson(ctx, h); err != nil {
			return err
		}
	}
	list, err := tx.Lessons(ctx, project, false)
	if err != nil {
		return err
	}
	hot, archive := Sweep(list, tx.Now(), PolicyOf(q))
	rules := make([]string, 0, len(archive))
	for _, l := range archive {
		rules = append(rules, l.Rule)
	}
	if err := tx.ArchiveLessons(ctx, project, rules); err != nil {
		return err
	}
	return propose(ctx, tx, project, q, window, hot)
}

// propose opens a check task and its learn row for each enforceable lesson in hot with q.PromoteAfter hits and none
// yet, while fewer than q.AutoTaskLimit check tasks are open.
func propose(ctx context.Context, tx *store.Tx, project string, q config.Quality, window time.Duration,
	hot []model.Lesson) error {
	open, err := tx.OpenCheckTasks(ctx, project)
	if err != nil {
		return err
	}
	for _, l := range hot {
		if open >= q.AutoTaskLimit {
			return nil
		}
		if !l.Enforceable() || l.Proposal != "" || l.Hits < q.PromoteAfter {
			continue
		}
		id, err := tx.NextTaskID(ctx, project)
		if err != nil {
			return err
		}
		title := ProposalTitle + l.Rule
		text := fmt.Sprintf("%s\n\nThe lesson %q (rule %s) has %d hits in reviews and retros since %s; its rung is "+
			"%s, so a %s can hold it. Add that check to the project's CI mirror so the rule no longer needs a "+
			"reviewer, with a test that the check fails on a breach.", title, l.Text, l.Rule, l.Hits,
			l.First.Format(time.DateOnly), l.Layer, l.Layer)
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: project, Shape: model.ShapePR, Title: title,
			Prompt: text, OwnerTask: true, Priority: model.PriorityHigh}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: project,
			Cause: model.ReviewRuleCause(l.Rule), Count: l.Hits, Threshold: q.PromoteAfter, Window: window,
			Kind: model.LearnCheck}); err != nil {
			return err
		}
		if err := tx.SetLessonProposal(ctx, project, l.Rule, id); err != nil {
			return err
		}
		open++
	}
	return nil
}
