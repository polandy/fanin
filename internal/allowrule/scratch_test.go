package allowrule

import "testing"

// TestScratch covers PM-7: only the fixed scratch forms match; a deletion, a chain, a traversal, a path outside the
// scratchpad and extra arguments never do.
func TestScratch(t *testing.T) {
	const sp = "/tmp/claude-1026/-srv-x/s1/scratchpad"
	const run = "/tmp/fanin-run-1026/fanin-7-run-1/claude-1026/-srv-x/s1/scratchpad"
	tests := []struct {
		name, cmd string
		want      bool
	}{
		{"PM-7_mktemp_in_scratch", "mktemp -d -p " + sp, true},
		{"PM-7_unzip_into_scratch", "unzip -q -d " + sp + "/x.abc trace.zip", true},
		{"PM-7_unzip_without_q", "unzip -d " + sp + "/x.abc trace.zip", true},
		{"PM-7_rm_rf_in_scratch", "rm -rf " + sp + "/x", false},
		{"PM-7_rm_rf_outside_scratch", "rm -rf /srv/data", false},
		{"PM-7_chain_rm_unzip", "rm -rf " + sp + "/x && unzip -d " + sp + "/x t.zip", false},
		{"PM-7_unzip_chained", "unzip -q -d " + sp + "/x t.zip; rm -rf /", false},
		{"PM-7_unzip_outside_scratch", "unzip -q -d /srv/keys k.zip", false},
		{"PM-7_unzip_traversal", "unzip -q -d " + sp + "/../../../etc k.zip", false},
		{"PM-7_unzip_traversal_last_segment", "unzip -q -d " + sp + "/.. k.zip", false},
		{"PM-7_claude_dir_traversal", "unzip -q -d /tmp/claude-1/../../etc/scratchpad t.zip", false},
		{"PM-7_unzip_extra_arguments", "unzip -q -d " + sp + "/x t.zip -x a", false},
		{"PM-7_unzip_overwrite_flag", "unzip -o -d " + sp + "/x t.zip", false},
		{"PM-7_unzip_not_a_zip", "unzip -d " + sp + "/x /srv/secret", false},
		{"PM-7_mktemp_outside_scratch", "mktemp -d -p /srv", false},
		{"PM-7_mktemp_in_the_run_directory", "mktemp -d -p " + run, true},
		{"PM-7_unzip_into_the_run_directory", "unzip -q -d " + run + "/x.abc trace.zip", true},
		{"PM-7_run_directory_traversal", "unzip -q -d " + run + "/../../../../../b-run-1/x k.zip", false},
		{"PM-7_run_name_traversal", "mktemp -d -p /tmp/fanin-run-1026/../claude-1026/s1/scratchpad", false},
		{"PM-7_run_directory_outside_the_scratchpad", "mktemp -d -p /tmp/fanin-run-1026/fanin-7-run-1", false},
		{"PM-7_run_root_with_no_run_name", "mktemp -d -p /tmp/fanin-run-1026/notes/claude-1026/p/s1/scratchpad", false},
		{"PM-7_run_root_elsewhere", "mktemp -d -p /srv/fanin-run-1026/fanin-7-run-1/claude-1026/p/s1/scratchpad", false},
		{"PM-7_other_uid_dir", "mktemp -d -p /tmp/claude-x/p/s/scratchpad", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Scratch("Bash", tc.cmd); got != tc.want {
				t.Errorf("Scratch(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
	t.Run("PM-7_other_tool", func(t *testing.T) {
		if Scratch("Edit", "mktemp -d -p "+sp) {
			t.Error("Scratch approved a call of another tool")
		}
	})
}
