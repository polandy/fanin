package config

// serial_parallel values: whether a serial project runs tasks with disjoint allowed_paths side by side (CH-60), or
// one task per lane (CH-64).
const (
	SerialParallelOff      = "off"
	SerialParallelDisjoint = "disjoint"
	SerialParallelLanes    = "lanes"
)
