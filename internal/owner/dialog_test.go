package owner

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
)

func TestAskDialogPages(t *testing.T) {
	for _, c := range []struct {
		name   string
		d      Dialog
		shows  string
		labels int
	}{
		{"AW-70_the_screen", Dialog{Text: "unreadable", Screen: "[ ] Cheese"}, "[ ] Cheese", 2},
		{"AW-70_the_text_without_a_screen", Dialog{Text: "Pick some"}, "Pick some", 2},
		{"AW-70_nothing_to_show", Dialog{}, unreadableDialog, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			c.d.TaskID, c.d.RunID = taskID, runID
			id, err := e.svc.AskDialog(t.Context(), c.d)
			if err != nil {
				t.Fatal(err)
			}
			q, err := e.st.Question(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if !q.PaneOnly() || q.Question != paneOnlyText+c.shows || len(q.Options) != c.labels {
				t.Errorf("question = %+v, want a pane question showing %q", q, c.shows)
			}
		})
	}
	t.Run("OA-105_the_marked_option_is_recommended", func(t *testing.T) {
		e := newEnv(t)
		id, err := e.svc.AskDialog(t.Context(), Dialog{TaskID: taskID, RunID: runID, Text: sizeAsked,
			Options: []string{"Small", "Large " + model.RecommendedMark, "Type something else"}})
		if err != nil {
			t.Fatal(err)
		}
		q, err := e.st.Question(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if q.Recommended != 1 || !q.Options[2].FreeText || q.PaneOnly() {
			t.Errorf("question = %+v, want option 2 recommended and option 3 as free text", q)
		}
		if strings.Contains(q.Question, paneOnlyText) {
			t.Errorf("question = %q, want the dialog text", q.Question)
		}
	})
}

// sizeAsked is the text of a later dialog page.
const sizeAsked = "Size?"

// lockedOut reports whether a goroutine waits for a mutex inside AskDialog.
func lockedOut() bool {
	buf := make([]byte, 1<<20)
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if strings.Contains(g, ".AskDialog(") && strings.Contains(g, "sync.(*Mutex).Lock") {
			return true
		}
	}
	return false
}

// TestAskDialogDuringADelivery is not parallel: lockedOut looks at every goroutine of the process.
func TestAskDialogDuringADelivery(t *testing.T) {
	parallelTests.Store(t, true)
	e := newEnv(t)
	first, err := e.svc.AskDialog(t.Context(), Dialog{TaskID: taskID, RunID: runID, Text: "Colour?", Options: yesNo()})
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan error, 1)
	e.del.during = func() {
		safego.Go(t.Context(), slog.Default(), func(ctx context.Context) {
			_, err := e.svc.AskDialog(ctx, Dialog{TaskID: taskID, RunID: runID, Text: sizeAsked, Options: yesNo()})
			asked <- err
		})
		for !lockedOut() && len(asked) == 0 {
			runtime.Gosched()
		}
	}
	if _, err := e.svc.Answer(t.Context(), taskID, "2", Ref{}); err != nil {
		t.Errorf("OA-105 Answer = %v, want it recorded", err)
	}
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	q, err := e.st.Question(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if q.Answer != yesNo()[1] || q.AnsweredBy != model.AnsweredByOwner {
		t.Errorf("OA-105 first question answered %q by %q, want the owner's %q", q.Answer, q.AnsweredBy, yesNo()[1])
	}
	open, err := e.st.OpenQuestions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Question != sizeAsked {
		t.Errorf("OA-105 open questions = %+v, want the next page's", open)
	}
}
