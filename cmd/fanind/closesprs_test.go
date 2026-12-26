package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
)

func TestClosesPRsOf(t *testing.T) {
	cfg := config.Config{Projects: []config.Project{
		{Name: "driven", Loop: config.LoopFanin},
		{Name: "frozen", Loop: config.LoopBash},
	}}
	closes := closesPRsOf(cfg)
	for _, tc := range []struct {
		project string
		want    bool
	}{{"driven", true}, {"frozen", false}, {projGone, false}} {
		t.Run("UT-16 a cancel closes the PR of a loop: fanin project only: "+tc.project, func(t *testing.T) {
			if got := closes(tc.project); got != tc.want {
				t.Errorf("closesPRsOf(%q) = %t, want %t", tc.project, got, tc.want)
			}
		})
	}
}
