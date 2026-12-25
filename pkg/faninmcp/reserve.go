package faninmcp

import (
	"fmt"
	"net/url"
	"strings"
)

// ReservePath is the daemon route that reserves the next number of a numbered series for a run's task.
func ReservePath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/reserve" }

// Reserve is the input of fanin_reserve: the series to take a number of.
type Reserve struct {
	Series  string `json:"series" jsonschema:"the series pattern as the prompt lists it, or a path of a file of that series"`
	Further bool   `json:"further,omitempty" jsonschema:"true reserves one more number, for a second new file of the series"`
}

// ReserveAnswer is fanind's answer to a reserve call: the series pattern and the number, zero-padded.
type ReserveAnswer struct {
	Series string `json:"series"`
	Number string `json:"number"`
	// Held is a number the task had before the call.
	Held bool `json:"held,omitempty"`
	// Numbers are all the task holds in the series, ascending.
	Numbers []string `json:"numbers,omitempty"`
}

// Text renders the answer for the worker.
func (a ReserveAnswer) Text() string {
	state := "is reserved for"
	if a.Held {
		state = "is already held by"
	}
	all := ""
	if len(a.Numbers) > 1 {
		all = " (it holds " + strings.Join(a.Numbers, ", ") + ")"
	}
	return fmt.Sprintf("number %s of series %s %s this task%s; name the new file with it. Calling again returns the "+
		"same number, further: true gives another one for a further file", a.Number, a.Series, state, all)
}
