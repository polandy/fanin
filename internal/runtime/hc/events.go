package hc

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/runtime"
)

// The methods of an events.subscribe notification; a line without one is a snapshot.
const (
	methodEvent     = "event"
	methodHeartbeat = "heartbeat"
	methodMissed    = "missed"
)

// The event types the adapter reads; any other type is no fact for it.
const (
	eventStatus    = "status"
	eventTurn      = "turn"
	eventTitle     = "title"
	eventFinished  = "finished"
	eventRemoved   = "removed"
	eventLost      = "lost"
	eventRestarted = "restarted"
)

// The root record states claude reports to hc.
const (
	StatusWorking = "working"
	StatusBlocked = "blocked"
	StatusDone    = "done"
	StatusIdle    = "idle"
	StatusError   = "error"
)

// The kinds of a blocked root record.
const (
	BlockQuestion   = "question"
	BlockPermission = "permission"
	BlockAuth       = "auth"
)

var statuses = []string{StatusWorking, StatusBlocked, StatusDone, StatusIdle, StatusError}

// lineKind says what one events line is.
type lineKind int

const (
	lineHeartbeat lineKind = iota
	lineMissed
	// lineStatus is a status event or a snapshot's root record.
	lineStatus
	// lineActivity is a turn or title event: no state, but the agent is doing something.
	lineActivity
	// lineGone is a finished or removed terminal.
	lineGone
	// lineEnd is a lost terminal or a restarted core: the stream must be opened again.
	lineEnd
	lineOther
)

// record is a root status record.
type record struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	Msg   string `json:"msg"`
}

// line is one parsed events line.
type line struct {
	kind lineKind
	seq  int
	// snapshot marks the first line of a stream; it carries no child records.
	snapshot bool
	// root and children are set on a status line; reported is false for a terminal that never reported.
	root     record
	children int
	reported bool
	exitCode *int
}

type wireTerminal struct {
	Address  string `json:"address"`
	State    string `json:"state"`
	ExitCode *int   `json:"exit_code"`
	Reported bool   `json:"reported"`
	Status   record `json:"status"`
}

type wireData struct {
	Records  map[string]json.RawMessage `json:"records"`
	Reported bool                       `json:"reported"`
	Status   record                     `json:"status"`
	ExitCode *int                       `json:"exit_code"`
}

type wireLine struct {
	Method string `json:"method"`
	Params struct {
		Seq  int      `json:"seq"`
		Type string   `json:"type"`
		Data wireData `json:"data"`
	} `json:"params"`
	Seq       int             `json:"seq"`
	Terminals *[]wireTerminal `json:"terminals"`
}

// parse reads one events line; a snapshot of a finished terminal is lineGone.
func parse(text string) (line, error) {
	var w wireLine
	if err := json.Unmarshal([]byte(text), &w); err != nil {
		return line{}, fmt.Errorf("%w: hc events line %q: %w", runtime.ErrOddAnswer, cut(text), err)
	}
	if w.Method == "" {
		return snapshotLine(w, text)
	}
	l := line{seq: w.Params.Seq}
	switch w.Method {
	case methodHeartbeat:
		l.kind = lineHeartbeat
	case methodMissed:
		l.kind = lineMissed
	case methodEvent:
		l.kind = eventKind(w.Params.Type)
		d := w.Params.Data
		l.root, l.children, l.reported, l.exitCode = d.Status, len(d.Records), d.Reported, d.ExitCode
	default:
		return line{}, fmt.Errorf("%w: hc events method %q in %q", runtime.ErrOddAnswer, w.Method, cut(text))
	}
	if l.kind == lineStatus && l.reported {
		return l, checkState(l.root.State)
	}
	return l, nil
}

func snapshotLine(w wireLine, text string) (line, error) {
	if w.Terminals == nil || len(*w.Terminals) != 1 {
		return line{}, fmt.Errorf("%w: hc events snapshot without its one terminal: %q", runtime.ErrOddAnswer, cut(text))
	}
	t := (*w.Terminals)[0]
	l := line{kind: lineStatus, seq: w.Seq, snapshot: true, root: t.Status, reported: t.Reported, exitCode: t.ExitCode}
	switch t.State {
	case StateFinished:
		l.kind = lineGone
		return l, nil
	case StateLive:
	default:
		return line{}, fmt.Errorf("%w: hc calls terminal %s %q; want %s or %s", runtime.ErrOddAnswer, t.Address, t.State,
			StateLive, StateFinished)
	}
	if !l.reported {
		return l, nil
	}
	return l, checkState(l.root.State)
}

func eventKind(typ string) lineKind {
	switch typ {
	case eventStatus:
		return lineStatus
	case eventTurn, eventTitle:
		return lineActivity
	case eventFinished, eventRemoved:
		return lineGone
	case eventLost, eventRestarted:
		return lineEnd
	}
	return lineOther
}

func checkState(s string) error {
	if !slices.Contains(statuses, s) {
		return fmt.Errorf("%w: hc reports claude as %q; want one of %v", runtime.ErrOddAnswer, s, statuses)
	}
	return nil
}

func cut(s string) string { return tail([]byte(s)) }
