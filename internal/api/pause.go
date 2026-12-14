package api

import (
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/palette"
	"github.com/polandy/fanin/internal/store"
)

// pauseOf is the pause of project, nil when it has none.
func pauseOf(pauses []store.Pause, project string) *store.Pause {
	if i := slices.IndexFunc(pauses, func(p store.Pause) bool { return p.Project == project }); i >= 0 {
		return &pauses[i]
	}
	return nil
}

// projectInfo is the info entry of project; resolve may be nil. A resolve error keeps the entry with the error.
func projectInfo(project string, pause *store.Pause, resolve ProjectResolver) wire.ProjectInfo {
	info := wire.ProjectInfo{Color: palette.Derived(project), ColorSource: wire.ColorDerived}
	if resolve != nil {
		got, err := resolve(project)
		if err != nil {
			info.Error = err.Error()
		} else {
			info = got
		}
	}
	info.Name, info.Paused = project, pause != nil
	if pause != nil {
		info.PausedSince = &pause.RequestedAt
		info.PauseSource = wire.PauseSourceOwner
		if !pause.ResumeAt.IsZero() {
			info.ResumeAt = &pause.ResumeAt
		}
	}
	return info
}
