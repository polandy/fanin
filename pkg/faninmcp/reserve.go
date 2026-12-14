package faninmcp

import (
	"fmt"
	"net/url"
)

// ReservePath is the daemon route that reserves the next number of a numbered series for a run's task.
func ReservePath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/reserve" }

// Reserve is the input of fanin_reserve: the series to take the next number of.
type Reserve struct {
	Series string `json:"series" jsonschema:"the series pattern as the prompt lists it, or a path of a file of that series"`
}

// ReserveAnswer is fanind's answer to a reserve call: the series pattern and the number, zero-padded.
type ReserveAnswer struct {
	Series string `json:"series"`
	Number string `json:"number"`
}

// Text renders the answer for the worker.
func (a ReserveAnswer) Text() string {
	return fmt.Sprintf("number %s of series %s is reserved for this task; name the new file with it, "+
		"and call fanin_reserve again for each further file of the series", a.Number, a.Series)
}
