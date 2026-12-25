package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var _ forge.MergeBases = (*github.Client)(nil)

func TestMergeBase(t *testing.T) {
	t.Run("QL-6_reads_the_merge_base_of_the_PR", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(compareArgv, testutil.Reply{Stdout: `{"merge_base_commit":{"sha":"b45e"}}`})
		if got, err := c.MergeBase(context.Background(), repo, number, headSHA); err != nil || got != "b45e" {
			t.Errorf("MergeBase = %q, %v; want b45e", got, err)
		}
	})
	for name, reply := range map[string]string{"broken_JSON": "{", "no_merge_base": `{"ahead_by":0}`} {
		t.Run("QL-6_"+name+"_is_unreadable", func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
			r.Expect(compareArgv, testutil.Reply{Stdout: reply})
			if _, err := c.MergeBase(context.Background(), repo, number, headSHA); !errors.Is(err, forge.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
	t.Run("QL-6_a_failed_PR_read_keeps_its_cause", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if _, err := c.MergeBase(context.Background(), repo, number, headSHA); !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %v, want ErrNetwork", err)
		}
	})
	t.Run("QL-6_a_rate_limited_compare_stays_recognisable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(compareArgv, testutil.Reply{ExitCode: 1, Stderr: primaryStderr})
		r.Expect(rateLimitArgv, testutil.Reply{Stdout: noneUsedUp})
		if _, err := c.MergeBase(context.Background(), repo, number, headSHA); !errors.Is(err, forge.ErrRateLimited) {
			t.Errorf("err = %v, want ErrRateLimited", err)
		}
	})
	t.Run("QL-6_a_moved_head_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		if _, err := c.MergeBase(context.Background(), repo, number, "fff"); !errors.Is(err, forge.ErrHeadMoved) {
			t.Errorf("err = %v, want ErrHeadMoved", err)
		}
	})
}
