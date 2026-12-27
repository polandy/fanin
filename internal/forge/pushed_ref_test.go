package forge_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

const (
	base = "main"
	feat = "feat/widget"
	full = "fanin/full"
	lint = "lint"
)

// see SCENARIOS MG-51
func TestOwnRefCheck(t *testing.T) {
	for _, tc := range []struct {
		ref forge.OwnRef
		on  string
		ok  bool
	}{
		{full, base, true},
		{"fanin/train", base, true},
		{full, full, false},
		{base, base, false},
		{feat, base, false},
		{"fanin/other", base, false},
		{"fanin/full/x", base, false},
		{"refs/heads/fanin/full", base, false},
		{"", base, false},
	} {
		t.Run("MG-51_"+string(tc.ref)+"_on_"+tc.on, func(t *testing.T) {
			err := tc.ref.Check(tc.on)
			if tc.ok != (err == nil) || !tc.ok && !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("Check = %v, want allowed %v", err, tc.ok)
			}
		})
	}
}

// see SCENARIOS MG-51
func TestOwnHead(t *testing.T) {
	for _, tc := range []struct {
		name, head string
		fork, ok   bool
	}{
		{"the_repo's_own_head", repo, false, true},
		{"another_spelling_of_the_repo", "Acme/Widget", false, true},
		{"a_fork", "worker/widget", false, false},
		{"a_head_the_forge_marks_as_a_fork's", repo, true, false},
		{"an_unreadable_origin", "", false, false},
	} {
		t.Run("MG-51_"+tc.name, func(t *testing.T) {
			err := forge.OwnHead(forge.PR{Repo: repo, Number: 42, HeadRepo: tc.head, Fork: tc.fork})
			if tc.ok != (err == nil) || !tc.ok && !errors.Is(err, forge.ErrForkHead) {
				t.Errorf("OwnHead = %v, want allowed %v", err, tc.ok)
			}
		})
	}
	t.Run("MG-51_an_unnamed_repo_owns_no_head", func(t *testing.T) {
		if err := forge.OwnHead(forge.PR{}); !errors.Is(err, forge.ErrForkHead) {
			t.Errorf("OwnHead = %v, want %v", err, forge.ErrForkHead)
		}
	})
}

// see SCENARIOS MG-51
func TestIsGitHubRemote(t *testing.T) {
	const at = "@" // apart, so that no URL reads as an e-mail address
	for _, tc := range []struct {
		remote string
		want   bool
	}{
		{"git@github.com:acme/widget.git", true},
		{"git@github.com:acme/widget", true},
		{"github.com:acme/widget.git", true},
		{"https://github.com/acme/widget.git", true},
		{"https://user" + at + "GitHub.com/acme/widget", true},
		{"ssh://git@github.com/acme/widget.git", true},
		{"ssh://git@ssh.github.com:443/acme/widget.git", true},
		{"ssh://git@github.com:22/acme/widget", true},
		{"https://user:to-ken_1" + at + "github.com:443/acme/widget.git", true},
		{"https://other.example/acme/widget.git", false},
		{"https://github.com.other.example/acme/widget.git", false},
		{"https://github.com" + at + "other.example/acme/widget.git", false},
		{"git@other.example:acme/widget.git", false},
		{"git@github.com" + at + "other.example:acme/widget.git", false},
		{"/srv/dir/acme/widget", false},
		{"../acme/widget", false},
		{"acme/widget", false},
		{"./git@github.com:acme/widget", false},
		{"file:///srv/acme/widget", false},
		{"file://github.com/acme/widget", false},
		{"http://github.com/acme/widget.git", false},
		{"ext::sh -c x github.com:acme/widget", false},
		{"https://github.com/worker/widget.git", false},
		{"https://github.com/dir/acme/widget.git", false},
		{"https://github.com/acme%2Fwidget", false},
		{"https://github.com/acme/widget?x=1", false},
		{"https://github.com/acme/widget#x", false},
		{"git@github.com:worker/widget.git", false},
		{"https://github.com/%zz", false},
		{"ssh://other.example%2F" + at + "github.com/acme/widget", false}, // git connects to other.example
		{"[other.example]" + at + "github.com:acme/widget", false},        // git connects to other.example
		{"[git" + at + "other.example]" + at + "github.com:acme/widget", false},
		{"https://other.example%2F" + at + "github.com/acme/widget", false},
		{"https://other.example\\" + at + "github.com/acme/widget", false},
		{"-oProxyCommand=x" + at + "github.com:acme/widget", false},
		{"ssh://-oProxyCommand=x" + at + "github.com/acme/widget", false},
		{"https://github.com:8443/acme/widget", false},
		{"ssh://git" + at + "github.com:2222/acme/widget", false},
		{"git@github.com:acme/widget\n", false},
		{"", false},
	} {
		t.Run("MG-51_"+tc.remote, func(t *testing.T) {
			if got := forge.IsGitHubRemote(tc.remote, repo); got != tc.want {
				t.Errorf("IsGitHubRemote(%q) = %v, want %v", tc.remote, got, tc.want)
			}
		})
	}
}

// see SCENARIOS MG-51
func TestIsCommitID(t *testing.T) {
	for id, want := range map[string]bool{
		strings.Repeat("a1", 20): true, strings.Repeat("a1", 32): true, strings.Repeat("a1", 21): false,
		strings.Repeat("A1", 20): false, "abc1234": false, base: false, "": false,
		"-" + strings.Repeat("a", 39): false, strings.Repeat("a1", 20) + "\n": false,
	} {
		if got := forge.IsCommitID(id); got != want {
			t.Errorf("MG-51 IsCommitID(%q) = %v, want %v", id, got, want)
		}
	}
}

// see SCENARIOS MG-53
func TestLatestPerRef(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	run := func(ref, name string, state forge.CheckState, id int64, min int) forge.RefCheck {
		done := at.Add(time.Duration(min) * time.Minute)
		return forge.RefCheck{Ref: ref, Check: forge.Check{Name: name, Workflow: "ci", State: state, RunID: id, StartedAt: done,
			UpdatedAt: done}}
	}
	t.Run("MG-53_a_newer_run_hides_an_older_one_of_its_own_ref_only", func(t *testing.T) {
		red := run(feat, lint, forge.CheckFailure, 1, 1)
		skipped := run(full, lint, forge.CheckSkipped, 3, 9)
		rerun := run(full, "full set", forge.CheckSuccess, 3, 9)
		got := forge.LatestPerRef([]forge.RefCheck{run(full, "full set", forge.CheckFailure, 2, 5), red, skipped, rerun})
		if diff := cmp.Diff([]forge.RefCheck{skipped, rerun, red}, got); diff != "" {
			t.Errorf("LatestPerRef (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-53_no_checks_is_an_empty_list", func(t *testing.T) {
		if got := forge.LatestPerRef(nil); got == nil || len(got) != 0 {
			t.Errorf("LatestPerRef = %#v, want an empty list", got)
		}
	})
}
