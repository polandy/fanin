package sched

// wired binds the components of a Scheduler built as a literal to it, as New does; their maps stay nil like the
// literal's own.
func wired(s *Scheduler) *Scheduler {
	mq := &s.MergeQueue
	mq.d, mq.host = &s.d, s
	gc := &s.GateControl
	gc.d, gc.host = &s.d, s
	tm := &s.Timers
	tm.d, tm.host = &s.d, s
	rc := &s.Reconciler
	rc.d, rc.host = &s.d, s
	ad := &s.Admission
	ad.d, ad.host = &s.d, s
	return s
}
