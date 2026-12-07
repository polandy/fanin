package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// see SCENARIOS VF-10
func TestVerifyRunsWithoutVerifyRunIsAnError(t *testing.T) {
	v := &verifyRuns{}
	_, err := v.Verify(context.Background(), config.Project{Name: project}, model.Run{}, 7, "abc1234")
	if !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("Verify error = %v, want %v", err, runtime.ErrInvalidSpec)
	}
}
