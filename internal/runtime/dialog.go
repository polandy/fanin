package runtime

import (
	"time"

	"github.com/polandy/fanin/internal/runtime/screen"
)

// DialogSettle is how long after fanin's last input a dialog page is not judged, so none is taken half answered.
const DialogSettle = 5 * time.Second

// KeySubmit is the option number of "Submit answers" on the last page of a dialog with several questions.
const KeySubmit = "1"

// DialogCheck follows the pages of one blocked terminal; one observer owns it (SCENARIOS HC-26, AW-71).
type DialogCheck struct {
	key string
	// submitted is set once the final page got its key, until a question of another dialog shows.
	submitted bool
	// blurred is set by a first unreadable look after a page that was read.
	blurred bool
}

// Look takes the page the terminal shows under key and the event that reports it. submit says to press KeySubmit
// instead: once per dialog, on a final page. Otherwise ev is to be sent, as a Repeat when the page is not new; an ev
// without a Type is a first unreadable look after a readable page, which may be a repaint, and is not sent.
func (d *DialogCheck) Look(key string, final bool, ev RunEvent) (out RunEvent, submit bool) {
	if final && !d.submitted {
		d.key, d.submitted, d.blurred = key, true, false
		return RunEvent{}, true
	}
	unreadable := ev.Dialog == DialogUnreadable
	if unreadable && key != d.key && d.key != "" && !d.blurred {
		d.blurred = true
		return RunEvent{}, false
	}
	d.blurred = false
	if key != d.key && !final && !unreadable {
		d.submitted = false
	}
	ev.Type, ev.Repeat = RunEventDialog, key == d.key
	d.key = key
	return ev, false
}

// DialogEvent is the event of a dialog page; one that no option number answers has no Options.
func DialogEvent(p screen.Page) RunEvent {
	ev := RunEvent{Type: RunEventDialog, Dialog: p.Text, Screen: p.Shown}
	if p.Answerable() {
		ev.Options = p.Options
	}
	if ev.Dialog == "" {
		ev.Dialog = DialogUnreadable
	}
	return ev
}
