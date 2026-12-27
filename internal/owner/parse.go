package owner

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// Parse reads raw as an answer to q: an option number 1..MaxOptionNumber that q has, or free text when q allows
// it. Anything else is ErrInvalidAnswer, with the options (see SCENARIOS OA-1).
func Parse(q model.OwnerQuestion, raw string) (Delivery, error) {
	return ParseText(q, raw, "")
}

// ParseText is Parse with text for a free-text dialog option. With text, raw is empty or names that option; without
// text, that option is refused, as nothing would be typed.
func ParseText(q model.OwnerQuestion, raw, text string) (Delivery, error) {
	raw, text = strings.TrimSpace(raw), strings.TrimSpace(text)
	if text != "" {
		return parseTyped(q, raw, text)
	}
	mode := DeliverPrompt
	if q.Kind == model.QuestionDialog {
		mode = DeliverKey
	}
	if len(raw) == 1 && raw[0] >= '1' && raw[0] <= '0'+MaxOptionNumber {
		n := int(raw[0] - '0')
		if n <= len(q.Options) && q.Options[n-1].FreeText {
			return Delivery{}, fmt.Errorf("%w: option %d of question %q (%s) takes text; pass it with --text",
				ErrInvalidAnswer, n, q.ID, q.Options[n-1].Label)
		}
		if n <= len(q.Options) {
			return Delivery{Question: q, Mode: mode, Option: n, Text: q.Options[n-1].Label}, nil
		}
		return Delivery{}, fmt.Errorf("%w: option %d of question %q; pick one of %s", ErrInvalidAnswer, n, q.ID,
			optionList(q))
	}
	if raw != "" && q.AllowText {
		return Delivery{Question: q, Mode: DeliverPrompt, Text: raw}, nil
	}
	return Delivery{}, fmt.Errorf("%w: %q to question %q is no option number; %s", ErrInvalidAnswer, raw, q.ID,
		acceptedForm(q))
}

// acceptedForm names the answer forms q takes, for an error.
func acceptedForm(q model.OwnerQuestion) string {
	form := "answer with an option number, one of " + optionList(q)
	if q.Kind == model.QuestionStuck {
		form += fmt.Sprintf("; to resume with a note: %d --text NOTE", resumeNumber(q))
	}
	return form
}

// resumeNumber is the option number of the resume option of q, or 0.
func resumeNumber(q model.OwnerQuestion) int {
	return slices.IndexFunc(q.Options, func(o model.Option) bool { return o.Label == StuckResume }) + 1
}

// parseTyped reads text as the answer to a free-text dialog option, or to a question that allows text.
func parseTyped(q model.OwnerQuestion, raw, text string) (Delivery, error) {
	if q.Kind == model.QuestionMockup || q.Kind == model.QuestionMilestone || q.Kind == model.QuestionGated ||
		(q.Kind == model.QuestionStuck && slices.ContainsFunc(q.Options,
			func(o model.Option) bool { return o.FreeText })) {
		return parseMockupText(q, raw, text)
	}
	if q.Kind != model.QuestionDialog {
		if raw == "" && q.AllowText {
			return Delivery{Question: q, Mode: DeliverPrompt, Text: text}, nil
		}
		if n, err := strconv.Atoi(raw); q.AllowText && err == nil && n >= 1 && n <= len(q.Options) &&
			q.Kind != model.QuestionStuck {
			return Delivery{Question: q, Mode: DeliverPrompt, Option: n, Text: q.Options[n-1].Label, Typed: text}, nil
		}
		if q.Kind == model.QuestionStuck {
			return parseStuckNote(q, raw, text)
		}
		return Delivery{}, fmt.Errorf("%w: question %q takes no text, got %q with answer %q; %s",
			ErrInvalidAnswer, q.ID, text, raw, acceptedForm(q))
	}
	n := 0
	switch {
	case raw == "":
		for i, o := range q.Options {
			if o.FreeText {
				n = i + 1
				break
			}
		}
		if n == 0 {
			return Delivery{}, fmt.Errorf("%w: question %q has no free-text option for the text; pick one of %s",
				ErrInvalidAnswer, q.ID, optionList(q))
		}
	case len(raw) == 1 && raw[0] >= '1' && raw[0] <= '0'+MaxOptionNumber && int(raw[0]-'0') <= len(q.Options):
		n = int(raw[0] - '0')
		if !q.Options[n-1].FreeText {
			return Delivery{}, fmt.Errorf("%w: option %d of question %q (%s) is not a free-text option; "+
				"drop --text or pick one of %s", ErrInvalidAnswer, n, q.ID, q.Options[n-1].Label, optionList(q))
		}
	default:
		return Delivery{}, fmt.Errorf("%w: %q to question %q is no option number; pick one of %s",
			ErrInvalidAnswer, raw, q.ID, optionList(q))
	}
	return Delivery{Question: q, Mode: DeliverKey, Option: n, Text: q.Options[n-1].Label, Typed: text}, nil
}

func optionList(q model.OwnerQuestion) string {
	parts := make([]string, 0, len(q.Options))
	for i, o := range q.Options {
		parts = append(parts, fmt.Sprintf("%d) %s", i+1, o.Label))
	}
	return strings.Join(parts, ", ")
}

// parseMockupText reads text as the changes the owner asks of a mockup, or the hint of a stuck question: raw names the free-text option, or is empty
// for the first one.
func parseMockupText(q model.OwnerQuestion, raw, text string) (Delivery, error) {
	for i, o := range q.Options {
		if o.FreeText && (raw == "" || raw == strconv.Itoa(i+1)) {
			return Delivery{Question: q, Mode: DeliverPrompt, Option: i + 1, Text: o.Label, Typed: text}, nil
		}
	}
	label := MockupChanges
	if i := slices.IndexFunc(q.Options, func(o model.Option) bool { return o.FreeText }); i >= 0 {
		label = q.Options[i].Label
	}
	return Delivery{}, fmt.Errorf("%w: %q to question %q takes no text; only %q does, pick one of %s",
		ErrInvalidAnswer, raw, q.ID, label, optionList(q))
}

// parseStuckNote reads text as the note that goes with the resume option of a stuck question.
func parseStuckNote(q model.OwnerQuestion, raw, text string) (Delivery, error) {
	n := resumeNumber(q)
	if n == 0 || raw != strconv.Itoa(n) {
		return Delivery{}, fmt.Errorf("%w: a note (--text %q) goes only on resume, with its option number; "+
			"got answer %q for question %q; %s", ErrInvalidAnswer, text, raw, q.ID, acceptedForm(q))
	}
	return Delivery{Question: q, Mode: DeliverPrompt, Option: n, Text: StuckResume, Typed: text}, nil
}

// Dialog is a dialog read from a worker's pane: its text and the options it numbers. Without options no number
// answers it, and Screen is what the pane shows.
type Dialog struct {
	TaskID  model.TaskID
	RunID   model.RunID
	Text    string
	Options []string
	Screen  string
}

// paneOnlyText leads the question about a dialog page that fanin cannot answer (SCENARIOS AW-70).
const paneOnlyText = "The worker's pane shows a dialog page fanin cannot answer; answer it in the pane. It shows:\n"

// paneOnly is d as the question that shows the screen and presses nothing.
func (d Dialog) paneOnly() Dialog {
	if strings.TrimSpace(d.Screen) != "" {
		d.Text = d.Screen
	}
	if strings.TrimSpace(d.Text) == "" {
		d.Text = unreadableDialog
	}
	d.Text = paneOnlyText + d.Text
	d.Options = []string{model.PaneAnswered, model.PaneLookAgain}
	return d
}

// AskDialog asks a worker's dialog once per run and supersedes the run's other open dialogs (see SCENARIOS AW-9).
// Without options it asks for an answer in the pane (AW-70). It waits for an answer that is being delivered, so the
// next page never supersedes the question that answer is for.
func (s *Service) AskDialog(ctx context.Context, d Dialog) (string, error) {
	s.answering.Lock()
	defer s.answering.Unlock()
	if len(d.Options) == 0 {
		d = d.paneOnly()
	}
	text := strings.TrimSpace(d.Text)
	if text == "" {
		text = unreadableDialog
	}
	opts := make([]model.Option, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, model.Option{Label: o, FreeText: slices.Contains(model.FreeTextLabels, o)})
	}
	q := model.OwnerQuestion{TaskID: d.TaskID, RunID: d.RunID, Kind: model.QuestionDialog, Question: text,
		Cause: model.StopPane, Options: opts}
	q.Recommended = max(0, slices.IndexFunc(d.Options, func(o string) bool { return strings.Contains(o, model.RecommendedMark) }))
	id, err := s.askOnce(ctx, q, SupersededAnswer)
	if err != nil {
		return "", fmt.Errorf("owner: ask the dialog of task %q: %w", d.TaskID, err)
	}
	return id, nil
}
