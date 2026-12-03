package store

import (
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// StaleRevisionError is a task write at Expected while the row is at Actual; it matches ErrStaleRevision.
type StaleRevisionError struct {
	Task     model.TaskID
	Expected int64
	Actual   int64
}

// Error names the task, both revisions and the fix.
func (e *StaleRevisionError) Error() string {
	return fmt.Sprintf("%v: task %q is at revision %d, the write expected %d; read the task again and retry",
		ErrStaleRevision, e.Task, e.Actual, e.Expected)
}

// Is matches ErrStaleRevision.
func (e *StaleRevisionError) Is(target error) bool { return target == ErrStaleRevision }
