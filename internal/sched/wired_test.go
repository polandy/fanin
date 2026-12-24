package sched

import "github.com/polandy/fanin/internal/model"

// wired binds the components of a Scheduler built as a literal to it, as New does; but for covers, their maps stay nil like the
// literal's own.
func wired(s *Scheduler) *Scheduler {
	mq := &s.MergeQueue
	mq.d, mq.host = &s.d, s
	gc := &s.GateControl
	gc.d, gc.host = &s.d, s
	if gc.covers == nil {
		gc.covers = map[model.TaskID]goCover{}
	}
	tm := &s.Timers
	tm.d, tm.host = &s.d, s
	rc := &s.Reconciler
	rc.d, rc.host = &s.d, s
	ad := &s.Admission
	ad.d, ad.host = &s.d, s
	return s
}
