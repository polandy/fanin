package sched

import (
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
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
	// resume is what a restart left of the merge (SCENARIOS SP-18).
	resume resumeKind
	// lease covers the merge in the store (SCENARIOS WD-9).
	lease store.Lease
	// goHead is the head the owner's go was given for; the re-gate merges only that head (SCENARIOS MG-12).
	goHead string
	// checkedHead, when set, is the only head whose scope was checked; a re-gate of another ends as moved (GH-105).
	checkedHead string
	// decided marks a merge started on a verdict or a go given just now with p (SCENARIOS MG-50).
	decided bool
	// outdated marks a merge whose approval no longer holds: another project config, or its go ended (SCENARIOS MG-50).
	outdated bool
	// approvedHead is the head the merge was approved for, the only one it merges (SCENARIOS MG-20, MG-50).
	approvedHead string
	// mergedHead is the merged head; hookStarts, hookAttempt and hookHold are a restart's hook retry (MG-21, RP-26).
	mergedHead, hookHold    string
	hookStarts, hookAttempt int
	// diffLines is the lines the merged PR changed; 0 with diffKnown false when the diff was unreadable.
	diffLines int64
	diffKnown bool
	// outside marks a PR somebody else merged: the record says so, the hook still runs.
	outside bool
	// sync is the task's remembered base sync when the merge began; the zero value is none (SCENARIOS MG-37).
	sync ownSync
	// reviewed is the head fanin had reviewed last when the merge began (SCENARIOS OC-41).
	reviewed string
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

// mergeEnd is what a merge attempt left for the loop to do.
type mergeEnd struct {
	// held pauses the merge until the hold is lifted.
	held bool
	// blocked is a block the worker reported before the forge call: nothing merged (MG-41).
	blocked bool
	// red is a red re-gate: the worker gets a nudge.
	red     *gate.Result
	pending bool   // re-reads the gate; the merge follows its green
	limited bool   // with pending: a rate limit cut a read, so the merge is over and the gate decides anew (GH-107)
	finding bool   // with pending: an owner finding the go does not cover, so the go ends (MG-54)
	draft   bool   // a re-gate that still reads a draft PR: it waits for the owner again
	moved   bool   // a head other than the one the merge was for: the new head waits for a new gate and go
	made    string // the merge commit of fanind's branch update, "" when unknown (MG-43)
	own     bool   // moved only by fanind's own base sync: not counted (MG-37)
	// sync is the base sync the forge accepted while the PR still answers the old head: the gate reads on (MG-37).
	sync *ownSync
	// outdated is a merge decided for another head or project config: nothing merged, the gate decides anew (MG-50).
	outdated bool
	// policy is a merge the base branch policy refused for head: the gate is read again once (GH-25).
	policy bool
	// head is the refused head of policy, or the merged head of a record retry (RP-27).
	head string
	// clashed are the clashes the merge would land: the worker renumbers and the standing go merges its next green.
	clashed []clashNote
	// conflict is a merge the forge refused as not mergeable: a fresh run merges the base in, owner is the detail if the owner is asked (MG-23).
	conflict bool
	// owner moves the task to needs_owner with this detail.
	owner string
	// merged ends the merged task done with this detail.
	merged string
	err    error
	// retry is how a store error starts the merge again (SCENARIOS RP-27).
	retry retryKind
}
