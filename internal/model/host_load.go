package model

// HostLoadState is what the load judge says of a worker host (spec placement.md, The rule).
type HostLoadState string

// The load states; HostLoadUnknown is never room.
const (
	HostLoadRoom    HostLoadState = "room"
	HostLoadFull    HostLoadState = "full"
	HostLoadUnknown HostLoadState = "unknown"
)

// AllHostLoadStates lists every HostLoadState.
var AllHostLoadStates = []HostLoadState{HostLoadRoom, HostLoadFull, HostLoadUnknown}

// HostMeasure names what a load verdict was decided by.
type HostMeasure string

// The judged measures; HostMeasureReading is the age of the reading itself.
const (
	HostMeasureWorkers HostMeasure = "workers"
	HostMeasureDisk    HostMeasure = "disk"
	HostMeasureMemory  HostMeasure = "memory"
	HostMeasureLoad    HostMeasure = "load"
	HostMeasureSwap    HostMeasure = "swap"
	HostMeasureReading HostMeasure = "reading"
)

// AllHostMeasures lists every HostMeasure, in the order a verdict names them.
var AllHostMeasures = []HostMeasure{HostMeasureWorkers, HostMeasureDisk, HostMeasureMemory, HostMeasureLoad,
	HostMeasureSwap, HostMeasureReading}

// ProjectRank orders projects that wait for one host's free slot; it is not the queue rank of a task.
type ProjectRank string

// The project ranks; the empty rank counts as RankNormal.
const (
	RankTop    ProjectRank = "top"
	RankNormal ProjectRank = "normal"
)
