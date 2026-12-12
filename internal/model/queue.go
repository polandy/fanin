package model

// QueueEntry is one queued task of a project as the scheduler's picker sees it (SCENARIOS CH-47).
type QueueEntry struct {
	Task Task
	// Position counts from 1 in the order the picker tries the ready tasks; 0 while the task is not ready (it waits on an after).
	Position int
	// Overlap is true when the task's allowed paths overlap an active PR, which ranks it behind the others of its priority.
	Overlap bool
	// Wait says why the task does not start; nil when nothing holds it back.
	Wait *Waiting
}

// ProjectQueue is a project's queued tasks: the ready ones in pick order, then the waiting ones.
type ProjectQueue struct {
	Project string
	Paused  bool
	// Slots of MaxParallel are used.
	Slots       int
	MaxParallel int
	Entries     []QueueEntry
}
