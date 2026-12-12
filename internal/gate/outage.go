package gate

import (
	"fmt"
	"strconv"
	"strings"
)

// OutagePrefix opens the reason of a CauseOutage RED.
const OutagePrefix = "forge CI outage: "

// outage is the RED of a head whose checks never started because runs ended in startup_failure (GH-56).
func outage(head string, runs []int64) Result {
	ids := make([]string, len(runs))
	for i, id := range runs {
		ids[i] = strconv.FormatInt(id, 10)
	}
	noun := "run"
	if len(runs) > 1 {
		noun = "runs"
	}
	res := red(CauseOutage, fmt.Sprintf("%sworkflow %s %s ended in startup_failure on %s", OutagePrefix, noun,
		strings.Join(ids, ", "), head))
	res.Head = head
	return res
}
