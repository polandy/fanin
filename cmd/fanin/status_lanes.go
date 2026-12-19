package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// renderLanes renders one line per lane of a serial_parallel lanes project: the tasks that hold it or free, then
// its queued tasks and the first one's waiting line (SCENARIOS CH-68); empty for any other project.
func renderLanes(snap wire.Snapshot, project string) string {
	i := slices.IndexFunc(snap.ProjectInfo, func(p wire.ProjectInfo) bool { return p.Name == project })
	if i < 0 || len(snap.ProjectInfo[i].Lanes) == 0 {
		return ""
	}
	info := snap.ProjectInfo[i]
	reasons := nextReasons(snap, project)
	var sb strings.Builder
	for _, lane := range info.Lanes {
		sb.WriteString(laneLine(snap, info, lane, reasons) + "\n")
	}
	return sb.String()
}

// nextReasons maps each queued task the board lists under Next for project to why it waits.
func nextReasons(snap wire.Snapshot, project string) map[string]string {
	out := map[string]string{}
	for _, b := range snap.Board {
		if b.Project != project {
			continue
		}
		for _, t := range b.Next {
			if t.Reason != "" {
				out[t.ID] = t.Reason
			}
		}
	}
	return out
}

// laneLine is the status line of one lane: its holders or free, its queued count and the first waiting line.
func laneLine(snap wire.Snapshot, info wire.ProjectInfo, lane string, reasons map[string]string) string {
	var holders []string
	queued, wait := 0, ""
	for _, t := range snap.Tasks {
		if t.Project != info.Name || t.FixLane || laneOf(info, t.Lane) != lane {
			continue
		}
		switch model.TaskState(t.State) {
		case model.TaskBacklog:
		case model.TaskQueued:
			queued++
			if wait == "" && reasons[t.ID] != "" {
				wait = t.ID + " " + reasons[t.ID]
			}
		default:
			holders = append(holders, t.ID+" "+t.State)
		}
	}
	line := fmt.Sprintf("%slane %s: %s", overviewIndent, lane, cmp.Or(strings.Join(holders, ", "), laneFree))
	if queued > 0 {
		line += fmt.Sprintf("; %d queued", queued)
	}
	if wait != "" {
		line += ", " + wait
	}
	return line
}

// laneFree marks a lane no task holds.
const laneFree = "free"

// laneOf is lane when info names it, else the default lane, as the scheduler reads an unknown lane.
func laneOf(info wire.ProjectInfo, lane string) string {
	if slices.Contains(info.Lanes, lane) {
		return lane
	}
	return info.DefaultLane
}
