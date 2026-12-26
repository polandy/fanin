package model

import "fmt"

// Dimension is what a breakdown groups by.
type Dimension string

// The dimensions.
const (
	DimProject Dimension = "project"
	DimHost    Dimension = "host"
	DimModel   Dimension = "model"
	DimClass   Dimension = "class"
	DimKind    Dimension = "kind"
	DimCause   Dimension = "cause"
	DimSize    Dimension = "size"
	// DimFoundBy groups the escaped defects by their finder (SCENARIOS SF-104).
	DimFoundBy Dimension = "found_by"
)

// perHost marks the measures over the host slot hours, which belong to no project.
func (m Measure) perHost() bool { return m == MeasureSlotUtilisation || m == MeasurePeakWorkers }

// ParseDimension reads a by parameter for m: project for every measure but the per-host ones, host for
// slot_utilisation and peak_workers, model for tokens, model and size for the split measures, class for
// slot_occupancy, kind for the per-kind counts.
func ParseDimension(m Measure, s string) (Dimension, error) {
	d := Dimension(s)
	ok := false
	switch d {
	case DimProject:
		ok = !m.perHost()
	case DimHost:
		ok = m.perHost()
	case DimModel:
		ok = m == MeasureTokens || m.splits()
	case DimSize:
		ok = m.splits()
	case DimClass:
		ok = m == MeasureSlotOccupancy
	case DimKind:
		ok = m == MeasureQueuedWait || m == MeasureOwnerInterventions || m == MeasureOwnerTouches || m == MeasureRedCauses
	case DimCause:
		ok = m == MeasureOwnerTouches
	case DimFoundBy:
		ok = m == MeasureEscapedDefects
	}
	if !ok {
		return "", fmt.Errorf("%w by %q for metric %s; use project (host for slot_utilisation and peak_workers, model "+
			"for tokens, model or size for tokens_per_merge, first_review_ready_ratio and runs_per_merge, class for "+
			"slot_occupancy, kind for queued_wait, owner_interventions, owner_touches and red_causes, cause for "+
			"owner_touches, found_by for escaped_defects)", ErrUnknownDimension, s, m)
	}
	return d, nil
}
