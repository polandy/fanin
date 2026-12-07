package screen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnsentInputPaste_AW8(t *testing.T) {
	cases := []struct {
		name, text string
		want       bool
	}{
		{"paste in the framed box", "done\n──────\n❯ [Pasted text #1 +42 lines]\n──────\n  ⏵⏵ bypass", true},
		{"paste without a border above", "done\n\n❯ [Pasted text #1 +42 lines]\n  ⏵⏵ bypass", true},
		{"paste placeholder without a count", "done\n❯ [Pasted text #2]\n", true},
		{"empty box", "done\n──────\n❯\n──────\n  ⏵⏵ bypass", false},
		{"no box, no paste", "done\nworking on it", false},
		{"stale placeholder far above", "❯ [Pasted text #1 +4 lines]\na\nb\nc\nd\ne\nf\ng\nh", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Unsent(c.text, ""); got != c.want {
				t.Errorf("Unsent() = %v, want %v", got, c.want)
			}
		})
	}
}

// inlinePaste is a real screen with fanin's nudge inline in the box.
const inlinePaste = "claude-inline-paste.txt"

// sentNudge is the text fanin pasted into the terminal of claude-inline-paste.txt.
const sentNudge = "Your PR conflicts with the base branch: #428 RED: CONFLICTING; failed: integration failure. Merge " +
	"`origin/main` into your branch (`git fetch origin && git merge origin/main`), resolve the conflicts, fix anything " +
	"else it names in the same round and run the tests; never force-push without `--force-with-lease`. Push, then call " +
	"the MCP tool `fanin_report` once with `done_pr` and this PR's number (or run `fanin report` if you have no MCP)."

// The fixtures are real claude screens: a titled input box (--name), a no-break space after ❯ (SCENARIOS AW-48).
func TestUnsentClaudeScreens_AW48(t *testing.T) {
	cases := []struct {
		name, file, sent string
		want             bool
	}{
		{"collapsed paste in a titled box", "claude-paste-titled.txt", "", true},
		{"collapsed paste, sent text known", "claude-paste-titled.txt", sentNudge, true},
		{"inline paste wrapped in the box", inlinePaste, sentNudge, true},
		{"inline text fanin did not send", inlinePaste, "", false},
		{"inline text other than the sent one", inlinePaste, "go on with the task", false},
		{"claude's grey suggestion", "claude-suggestion.txt", sentNudge, false},
		{"claude's grey suggestion, nothing sent", "claude-suggestion.txt", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, err := os.ReadFile(filepath.Join("testdata", c.file))
			if err != nil {
				t.Fatal(err)
			}
			if got := Unsent(string(text), c.sent); got != c.want {
				t.Errorf("Unsent(%s) = %v, want %v", c.file, got, c.want)
			}
		})
	}
}

func TestUnsentHCEnvelope_AW48(t *testing.T) {
	box := func(input string) string {
		return "done\n──── fanin · a task · fanin-706-1 ─\n❯\u00a0" + input + "\n────────\n  footer"
	}
	cases := []struct {
		name, input string
		want        bool
	}{
		{"sent text in hc's envelope", `<hc from="t1vz fanin-706-1">do the task`, true},
		{"whole envelope in the box", `<hc from="t1vz fanin-706-1">do the task</hc>`, true},
		{"collapsed paste in hc's envelope", `<hc from="t1vz fanin-706-1">[Pasted text #1 +15 lines]`, true},
		{"other text in hc's envelope", `<hc from="t1vz fanin-706-1">go on`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Unsent(box(c.input), "do the task"); got != c.want {
				t.Errorf("Unsent(%q) = %v, want %v", c.input, got, c.want)
			}
		})
	}
}

func TestLastWordsTitledBox_AW48(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "claude-paste-titled.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := LastWords(string(text))
	want := "  DONE PR #428 review=pending\n✻ Crunched for 3s · done 2:35 PM"
	if !strings.HasSuffix(got, want) {
		t.Errorf("LastWords() = %q, want it to end with %q, above the titled box", got, want)
	}
}
