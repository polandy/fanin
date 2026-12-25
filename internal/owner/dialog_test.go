package owner

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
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
		id, err := e.svc.AskDialog(t.Context(), Dialog{TaskID: taskID, RunID: runID, Text: "Size?",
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
