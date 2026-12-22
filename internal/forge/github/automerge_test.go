package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	verbMerge   = "merge"
	flagSquash  = "--squash"
	flagAuto    = "--auto"
	flagBody    = "--body"
	flagSubject = "--subject"
)

var _ forge.AutoMerges = (*github.Client)(nil)

// see SCENARIOS MG-38
func TestBotPRs(t *testing.T) {
	argv := []string{"gh", "pr", verbList, flagRepo, repo, flagState, stateOpen, flagLimit, "1000", flagJSON,
		"number,author,baseRefName,autoMergeRequest"}
	t.Run("MG-38_lists_only_bot_PRs_with_their_auto_merge", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[
			{"number":1,"author":{"is_bot":true,"login":"app/dependabot"},"baseRefName":"main","autoMergeRequest":
				{"mergeMethod":"SQUASH","commitHeadline":"build: bump","commitBody":null}},
			{"number":2,"author":{"is_bot":true,"login":"app/renovate"},"baseRefName":"main","autoMergeRequest":null},
			{"number":3,"author":{"is_bot":false,"login":"ann"},"baseRefName":"main","autoMergeRequest":{"mergeMethod":"MERGE"}}]`})
		got, err := c.BotPRs(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		headline := "build: bump"
		want := []forge.BotPR{{Number: 1, BaseBranch: baseBranch, Auto: &forge.AutoMerge{Method: forge.MethodSquash,
			Subject: &headline}}, {Number: 2, BaseBranch: baseBranch}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("BotPRs (-want +got):\n%s", diff)
		}
	})
	for name, answer := range map[string]string{
		"an_object":         `{}`,
		"no_number":         `[{"author":{"is_bot":true},"baseRefName":"main"}]`,
		"no_base":           `[{"number":1,"author":{"is_bot":true}}]`,
		"no_author":         `[{"number":1,"baseRefName":"main"}]`,
		"no_bot_mark":       `[{"number":1,"author":{"login":"x"},"baseRefName":"main"}]`,
		"an_unknown_method": `[{"number":1,"author":{"is_bot":true},"baseRefName":"main","autoMergeRequest":{"mergeMethod":"OCTOPUS"}}]`,
	} {
		t.Run("MG-38_"+name+"_is_unreadable", func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, testutil.Reply{Stdout: answer})
			if got, err := c.BotPRs(context.Background(), repo); !errors.Is(err, forge.ErrUnreadable) || got != nil {
				t.Errorf("BotPRs = %v, %v; want nil, ErrUnreadable", got, err)
			}
		})
	}
	t.Run("MG-38_a_failed_list_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if _, err := c.BotPRs(context.Background(), repo); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
}

// see SCENARIOS MG-38
func TestSwitchAutoMerge(t *testing.T) {
	ctx := context.Background()
	merge := []string{"gh", "pr", verbMerge, "42", flagRepo, repo}
	headline, empty := subject, ""
	t.Run("MG-38_disable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(append(merge[:len(merge):len(merge)], "--disable-auto"), testutil.Reply{})
		if err := c.DisableAutoMerge(ctx, repo, number); err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		name string
		am   forge.AutoMerge
		args []string
	}{
		{"squash_with_its_message", forge.AutoMerge{Method: forge.MethodSquash, Subject: &headline, Body: &empty},
			[]string{flagSquash, flagAuto, flagSubject, subject, flagBody, ""}},
		{"merge_without_a_message", forge.AutoMerge{Method: forge.MethodMerge}, []string{"--merge", flagAuto}},
		{"rebase", forge.AutoMerge{Method: forge.MethodRebase}, []string{"--rebase", flagAuto}},
	} {
		t.Run("MG-38_restore_"+tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(append(merge[:len(merge):len(merge)], tc.args...), testutil.Reply{})
			if err := c.RestoreAutoMerge(ctx, repo, number, tc.am); err != nil {
				t.Error(err)
			}
		})
	}
	t.Run("MG-38_an_incomplete_request_never_reaches_gh", func(t *testing.T) {
		c, _ := newClient(t)
		for _, err := range []error{c.DisableAutoMerge(ctx, "", number), c.DisableAutoMerge(ctx, repo, 0),
			c.RestoreAutoMerge(ctx, repo, number, forge.AutoMerge{}),
			c.RestoreAutoMerge(ctx, repo, 0, forge.AutoMerge{Method: forge.MethodSquash})} {
			if !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		}
	})
}
