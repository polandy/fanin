package sched

import (
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// mergeJob is one merge attempt of a gating task after the owner's go.
type mergeJob struct {
	p   config.Project
	run model.Run
	pr  int
	// shape is the task's: a red re-gate of a PR task takes the PR path's nudges.
	shape model.Shape
	// regate reads the gate again under the lock: another merge may have landed since the last read.
	regate bool
	// heldWhy is the detail of the hold that paused the merge.
	heldWhy string
	// resume is what a restart left of the merge (SCENARIOS SP-18).
	resume resumeKind
	// lease covers the merge in the store (SCENARIOS WD-9).
	lease store.Lease
	// goHead is the head the owner's go was given for; the re-gate merges only that head (SCENARIOS MG-12).
	goHead string
	// readyHead is the head of the last green verdict, the merge's head without a go head or re-gate (MG-20).
	readyHead string
	// mergedHead is the merged head; hookStarts, hookAttempt and hookHold are a restart's hook retry (MG-21, RP-26).
	mergedHead, hookHold    string
	hookStarts, hookAttempt int
	// diffLines is the lines the merged PR changed; 0 with diffKnown false when the diff was unreadable.
	diffLines int64
	diffKnown bool
	// outside marks a PR somebody else merged: the record says so, the hook still runs.
	outside bool
}

// resumeKind is the part of a merge a restart cut off.
type resumeKind int

const (
	_ resumeKind = iota // no restart cut the merge off
	// resumeMerge reads the forge first: the merge may have landed before the stop.
	resumeMerge
	// resumeHook runs only the hook of a recorded merge.
	resumeHook
	// resumeRecord records a merge the forge made but the store did not take (SCENARIOS RP-27).
	resumeRecord
)

func (j mergeJob) ref() string { return "#" + strconv.Itoa(j.pr) }

// mergedDetail is the detail of j's recorded merge.
func (j mergeJob) mergedDetail() string {
	if j.outside {
		return MergedOutsideDetail + strconv.Itoa(j.pr)
	}
	return MergedDetail + j.ref()
}
