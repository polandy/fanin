package screen

import "testing"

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
			if got := UnsentInput(c.text); got != c.want {
				t.Errorf("UnsentInput() = %v, want %v", got, c.want)
			}
		})
	}
}
