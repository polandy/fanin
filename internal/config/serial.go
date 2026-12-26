package config

import "fmt"

// serial_parallel values: whether a serial project runs tasks with disjoint allowed_paths side by side (CH-60), one
// task per lane (CH-64), or any tasks up to max_parallel (CH-91).
const (
	SerialParallelOff        = "off"
	SerialParallelDisjoint   = "disjoint"
	SerialParallelLanes      = "lanes"
	SerialParallelOptimistic = "optimistic"
)

// ruleOptimistic is the rule of a project serial_parallel optimistic cannot run (SCENARIOS CH-94).
const ruleOptimistic = "optimistic"

// minOptimisticSlots is the lowest max_parallel serial_parallel optimistic takes: one slot is plain serial.
const minOptimisticSlots = 2

// checkOptimistic checks that serial_parallel optimistic comes with serial and at least two slots (SCENARIOS CH-94).
func checkOptimistic(path string, p Project) error {
	switch {
	case p.SerialParallel != SerialParallelOptimistic:
		return nil
	case !p.Serial:
		return refErr(path, "/serial_parallel", p.SerialParallel, ruleOptimistic, "set without serial: true",
			"set serial: true or drop serial_parallel")
	case p.MaxParallel < minOptimisticSlots:
		return refErr(path, "/max_parallel", fmt.Sprint(p.MaxParallel), ruleOptimistic,
			fmt.Sprintf("below %d with serial_parallel: %s", minOptimisticSlots, SerialParallelOptimistic),
			fmt.Sprintf("set max_parallel: %d or more, or drop serial_parallel", minOptimisticSlots))
	}
	return nil
}
