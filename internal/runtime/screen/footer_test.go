package screen

import "testing"

func TestLiveFooterMonitor_AW29(t *testing.T) {
	cases := []struct {
		name, text string
		want       FooterKind
	}{
		{"one monitor", "done\n❯\n  ⏵⏵ bypass permissions on · 1 monitor", FooterAgent},
		{"monitors", "done\n❯\n  ⏵⏵ bypass permissions on · 2 monitors", FooterAgent},
		{"shell and monitor", "done\n❯\n  ⏵⏵ bypass · 1 shell, 1 monitor", FooterShell},
		{"background monitor", "done\n❯\n  1 background monitor", FooterAgent},
		{"nothing", "done\n❯\n  ⏵⏵ bypass permissions on", FooterNone},
		{"stale monitor", "1 monitor\na\nb\nc\nd\ne\n❯", FooterNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := LiveFooter(c.text); got != c.want {
				t.Errorf("LiveFooter() = %v, want %v", got, c.want)
			}
		})
	}
}
