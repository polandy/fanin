package main

import (
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/owner"
)

// laneCheck checks a lane name against the live config's lanes of a project (SCENARIOS CH-66).
func laneCheck(live *config.Live) owner.LaneCheck {
	return func(project, lane string) error {
		p, ok := live.Current().Project(project)
		if !ok {
			return fmt.Errorf("project %s is no longer configured; check the config", project)
		}
		return p.CheckLane(lane)
	}
}
