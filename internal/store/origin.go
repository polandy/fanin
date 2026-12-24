package store

import (
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// originOf says where a live task came from; the first rule that matches wins (SCENARIOS SF-88).
func originOf(t model.Task) model.Origin {
	switch {
	case t.FixLane:
		return model.OriginFix
	case slices.Contains(t.Labels, model.LabelLearn), slices.Contains(t.Labels, model.LabelVerifyMaintain),
		strings.HasPrefix(t.Title, FollowUpTitle):
		return model.OriginFollowUp
	default:
		return model.OriginPlanned
	}
}
