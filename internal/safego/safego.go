// Package safego starts goroutines that cannot take the process down with a panic.
package safego

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
)

// ErrPanic marks an error made from a recovered panic.
var ErrPanic = errors.New("panic")

// PanicError is a recovered panic: its value and the stack of the panicking goroutine.
type PanicError struct {
	Value any
	Stack []byte
}

// Error names the panic value.
func (e *PanicError) Error() string { return fmt.Sprintf("%v: %v", ErrPanic, e.Value) }

// Is matches ErrPanic.
func (e *PanicError) Is(target error) bool { return target == ErrPanic }

// Go runs fn in a new goroutine; a panic is logged at error level with its stack and swallowed.
func Go(ctx context.Context, logger *slog.Logger, fn func(context.Context)) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorContext(ctx, "goroutine panic recovered", "panic", r, "stack", string(debug.Stack()))
			}
		}()
		fn(ctx)
	}()
}

// Call runs fn on the calling goroutine and returns its error; a panic comes back as a *PanicError.
func Call(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return fn(ctx)
}
