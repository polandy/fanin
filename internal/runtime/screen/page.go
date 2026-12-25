package screen

import (
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The limits of a dialog page read.
const (
	// PageLines is how many bottom lines are searched for a page whose options reach above DialogLines.
	PageLines = 80
	// ShownLimit caps the screen text of a page in runes.
	ShownLimit = 1200
	// UnreadableKey is the Key of a page without readable options.
	UnreadableKey = "unreadable"
)

// answeredMark is claude's tick behind an answered question's tab and its picked option.
const answeredMark = "✔"

// submitPage are the options of the last page of claude's question dialog.
var submitPage = []string{"Submit answers", "Cancel"}

var (
	// pageTabs is the tab bar of a dialog with several questions; group 1 holds the question tabs.
	pageTabs = regexp.MustCompile(`^Ask\s{2,}(\S.*\S)\s{2,}Submit$`)
	// singleTab is the header of a dialog with one question.
	singleTab = regexp.MustCompile(`^Ask · \S`)
	tabGap    = regexp.MustCompile(`\s{2,}`)
	// checkbox leads an option of a multi-select question.
	checkbox = regexp.MustCompile(`^\[[^\]]?\]\s+`)
)

// Page is one page of a dialog as claude's screen shows it (see SCENARIOS HC-26).
type Page struct {
	// Text is the question and its numbered options, Question the line above the first option; empty when unreadable.
	Text, Question string
	// Options are the option labels in order, without their numbers.
	Options []string
	// Key names the page whatever is ticked on it.
	Key string
	// Single says the dialog has one question only.
	Single bool
	// Multi says the options are checkboxes, which no single number answers.
	Multi bool
	// Final says this is the submit page and every question before it has its answer.
	Final bool
	// Shown is the page as the screen shows it, without blank lines and timers.
	Shown string
}

// Answerable reports whether one option number answers the page.
func (p Page) Answerable() bool { return len(p.Options) > 0 && !p.Multi }

// AskedIn reports whether msg, claude's status text, asks the page's question with its options.
func (p Page) AskedIn(msg string) bool {
	if p.Single {
		return true
	}
	msg = squeeze(msg)
	if p.Question == "" || !strings.Contains(msg, squeeze(p.Question)) {
		return false
	}
	for _, o := range p.Options {
		if o = bare(o); !slices.Contains(model.FreeTextLabels, o) && !strings.Contains(msg, squeeze(o)) {
			return false
		}
	}
	return true
}

// ParsePage reads the dialog page on the screen; one without options has UnreadableKey.
func ParsePage(text string) Page {
	d := findDialog(bottom(lines(text), DialogLines))
	if len(d.labels) == 0 {
		d = findDialog(bottom(lines(text), PageLines))
	}
	if len(d.labels) == 0 {
		return Page{Key: UnreadableKey, Shown: shown(bottom(lines(text), DialogLines))}
	}
	p := Page{Text: d.text(), Question: d.question, Options: d.labels}
	key := []string{d.question}
	for _, l := range d.labels {
		p.Multi = p.Multi || checkbox.MatchString(l)
		key = append(key, bare(l))
	}
	p.Key = strings.Join(key, "\n")
	top := d.first
	for i := d.first - 1; i >= 0 && !isBorder(d.lines[i]); i-- {
		top = i
		l := unframe(d.lines[i])
		if m := pageTabs.FindStringSubmatch(l); m != nil {
			p.Final = slices.Equal(d.labels, submitPage) && allAnswered(m[1])
			break
		}
		if p.Single = singleTab.MatchString(l); p.Single {
			break
		}
	}
	p.Shown = shown(d.lines[top:])
	return p
}

// allAnswered reports whether every question tab carries claude's tick.
func allAnswered(tabs string) bool {
	return !slices.ContainsFunc(tabGap.Split(tabs, -1), func(t string) bool { return !strings.HasSuffix(t, answeredMark) })
}

// bare is an option label without its checkbox and tick.
func bare(label string) string {
	return strings.TrimSpace(strings.TrimSuffix(checkbox.ReplaceAllString(label, ""), answeredMark))
}

// shown joins the lines of a page for the owner, cut to ShownLimit.
func shown(ls []string) string {
	var keep []string
	for _, l := range strings.Split(Fingerprint(strings.Join(ls, "\n")), "\n") {
		if strings.TrimSpace(l) != "" && !isBorder(l) {
			keep = append(keep, strings.TrimRight(l, " "))
		}
	}
	s := strings.Join(keep, "\n")
	if r := []rune(s); len(r) > ShownLimit {
		return string(r[:ShownLimit])
	}
	return s
}
