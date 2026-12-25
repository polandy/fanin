package sched

import (
	"cmp"
	"context"
	"fmt"
	"path"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// The verdict notes and question of merge.policy go (SCENARIOS MG-12).
const (
	// GoPolicyNote ends the verdict of a green PR that merge.policy go leaves for the owner's go.
	GoPolicyNote = "merge.policy go, the owner's go merges"
	// AutoPathsNote ends the verdict of a green PR whose files all match merge.auto_paths.
	AutoPathsNote = "merge.auto_paths, auto"
	// ReleaseNote ends the verdict of a green release PR: it never merges without the owner's go (SCENARIOS MG-13).
	ReleaseNote = "release PR, the owner's go merges"
	// FilesUnreadDetail leads the question of a PR whose changed files merge.auto_paths could not check.
	FilesUnreadDetail = "file list "
)

// goRule applies merge.policy go to the merge rule auto and note: only a PR whose files all match merge.auto_paths
// still merges on its own, any other waits for a go bound to the verdict's head.
func goRule(p config.Project, auto bool, note string, files []string) (bool, string) {
	switch {
	case auto && autoPaths(p, files):
		return true, AutoPathsNote
	case auto:
		return false, GoPolicyNote
	}
	return auto, note
}

// bindReady marks head as the one the merge rule or a standing go lets task id merge; a go for another head is dropped.
func (s *MergeQueue) bindReady(id model.TaskID, head string) {
	s.bindAsked(id, head)
	s.allowAsked(id)
}

// bindAsked marks head as the one the owner is asked about: it is no ready head before the go (SCENARIOS MG-50). A
// standing go for another head is dropped.
func (s *MergeQueue) bindAsked(id model.TaskID, head string) {
	if g := s.goHead[id]; g != "" && g != head {
		delete(s.goAgain, id)
		delete(s.goHead, id)
	}
	delete(s.readyHead, id)
	delete(s.askedHead, id)
	if head != "" {
		s.askedHead[id] = head
	}
}

// allowAsked makes the head task id asked about its ready head, once a go allows the merge.
func (s *MergeQueue) allowAsked(id model.TaskID) {
	if h := s.askedHead[id]; h != "" {
		s.readyHead[id] = h
		delete(s.askedHead, id)
	}
}

// standingGo says whether the standing go of task id was given for head.
func (s *MergeQueue) standingGo(id model.TaskID, head string) bool {
	return head != "" && s.goAgain[id] && s.goHead[id] == head
}

// ownerGo applies the owner's go on task id: the go is for head when it names one (a gated question's
// Go, MG-34), else for the head asked about. A go for a head the task moved past, or one the PR's conflict with
// its base overtook (CF-7), is refused.
func (s *MergeQueue) ownerGo(ctx context.Context, p config.Project, id model.TaskID, head string) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its go: %w", id, err)
	}
	h := cmp.Or(s.askedHead[id], s.readyHead[id])
	if late, err := s.goOvertaken(ctx, id); err != nil {
		return err
	} else if late {
		return s.host.refuseGo(ctx, p, id, cmp.Or(head, s.host.gatedHead(id)), conflictGo)
	}
	if head != "" {
		if cur := cmp.Or(s.host.gatedHead(id), h); cur != "" && cur != head {
			s.logFor(p.Name, id, "").WarnContext(ctx, "sched: go refused: it was given for an older PR head; the gate of "+
				"the new head asks again", "go_head", head, "head", cur)
			return nil
		}
		h = head
	}
	// A PR task's go before its verdict binds no head: it covers no owner finding.
	if task.Shape == model.ShapeAnalysis {
		h = cmp.Or(h, s.host.gatedHead(id))
	}
	if h != "" {
		s.goHead[id] = h
	}
	if err := s.host.closeGated(ctx, id); err != nil {
		return err
	}
	if err := s.host.freezeOnGo(ctx, p, task); err != nil {
		return err
	}
	s.allowAsked(id)
	return s.startMerge(ctx, p, id, false)
}

// dropUngivenGo ends the standing go of task id when the owner gave none for head nor any since the last verdict, or
// the merge line has it approved for another head: a merge that started on its own is no go for a PR that now needs one (SCENARIOS MG-40).
func (s *GateControl) dropUngivenGo(ctx context.Context, id model.TaskID, head string) error {
	if !s.host.goAgains()[id] || s.host.standingGo(id, head) {
		return nil
	}
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the go of %s: %w", id, err)
	}
	other, err := s.host.approvedOther(ctx, id, head)
	if err != nil {
		return err
	}
	if other || f.GoSeq <= f.VerdictSeq {
		delete(s.host.goAgains(), id)
	}
	return nil
}

// needsFiles reports whether the gate reads the PR's changed files with a final verdict v: a green analysis PR
// tells docs from code, merge.auto_paths checks a PR that would merge without the go (SCENARIOS MG-12).
func needsFiles(p config.Project, task model.Task, v gate.Verdict) bool {
	if v == gate.Red {
		return len(p.SourcePaths) > 0 && task.Shape != model.ShapeAnalysis
	}
	if task.Shape == model.ShapeAnalysis {
		return v == gate.Green
	}
	auto, _, _ := mergeRule(p, task, v)
	return auto && p.Merge.Policy == config.MergePolicyGo && len(p.Merge.AutoPaths) > 0
}

// autoPaths reports whether every one of files, at least one, matches a glob of p's merge.auto_paths.
func autoPaths(p config.Project, files []string) bool {
	return len(p.Merge.AutoPaths) > 0 && len(files) > 0 && len(scope.Outside(p.Merge.AutoPaths, files)) == 0
}

// MockupLabel marks a task whose PR is a mockup that the owner approves before it merges (SCENARIOS MG-13).
const MockupLabel = "design"

// ReleasePleaseBranch is the glob of the head branch of a release-please PR.
const ReleasePleaseBranch = "release-please--branches--*"

// IsReleaseBranch reports whether a PR head branch is a release PR's: the release-please branch or a glob of
// p's merge.release_branches.
func IsReleaseBranch(p config.Project, branch string) bool {
	if branch == "" {
		return false
	}
	for _, g := range append([]string{ReleasePleaseBranch}, p.Merge.ReleaseBranches...) {
		if ok, err := path.Match(g, branch); err == nil && ok {
			return true
		}
	}
	return false
}

// mergeRule says whether a final verdict v merges without the owner and the note of its verdict; ok is false for
// a verdict that never merges.
func mergeRule(p config.Project, task model.Task, v gate.Verdict) (auto bool, note string, ok bool) {
	switch v {
	case gate.GreenDocs:
		return true, DocsAutoNote, true
	case gate.GreenCode:
		return false, GateCodeNote, true
	case gate.NoCI:
		return false, NoCINote, true
	case gate.Green:
		if cmp.Or(task.WorkerKind, p.WorkerKind) != intake.KindOpencode {
			return true, AutoNote, true
		}
		if p.OCMerge == config.OCMergeManual {
			return false, OCManualNote, true
		}
		return true, OCAutoNote, true
	}
	return false, "", false
}
