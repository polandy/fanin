package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const pushBody = `{"ref":"refs/heads/feat/alpha-42","before":"1111111111111111111111111111111111111111",` +
	`"after":"2222222222222222222222222222222222222222","deleted":false}`

// headPush is one push a fakeHeads saw.
type headPush struct{ project, branch string }

// fakeHeads records the pushes it is handed.
type fakeHeads struct {
	got []headPush
	err error
}

func (f *fakeHeads) HeadSeen(_ context.Context, project, branch string) error {
	f.got = append(f.got, headPush{project, branch})
	return f.err
}

func TestPushWebhook(t *testing.T) {
	t.Run("GH-39_a_branch_push_hands_the_branch_to_the_scheduler", func(t *testing.T) {
		w, _, tasks := newWebhooks(t)
		heads := &fakeHeads{}
		w.UseHeads(heads)
		if d := receive(t, w, hookIssues, signed(eventPush, pushBody), pushBody); d.Outcome != OutcomeHeadSeen {
			t.Errorf("Receive = %+v; want %s", d, OutcomeHeadSeen)
		}
		if diff := cmp.Diff([]headPush{{projGH, "feat/alpha-42"}}, heads.got, cmp.AllowUnexported(headPush{})); diff != "" {
			t.Errorf("pushes (-want +got):\n%s", diff)
		}
		if got := tasks(); len(got) != 0 {
			t.Errorf("%d tasks, want none", len(got))
		}
	})

	for _, tc := range []struct{ name, body string }{
		{"GH-39_a_tag_push", strings.Replace(pushBody, "refs/heads/feat/alpha-42", "refs/tags/v1.0.0", 1)},
		{"GH-39_a_branch_deletion", strings.Replace(pushBody, `"deleted":false`, `"deleted":true`, 1)},
		{"GH-39_a_push_to_the_zero_sha", strings.Replace(pushBody, "2222222222222222222222222222222222222222",
			"0000000000000000000000000000000000000000", 1)},
	} {
		t.Run(tc.name+"_is_ignored", func(t *testing.T) {
			w, _, _ := newWebhooks(t)
			heads := &fakeHeads{}
			w.UseHeads(heads)
			if d := receive(t, w, hookIssues, signed(eventPush, tc.body), tc.body); d.Outcome != OutcomeIgnored {
				t.Errorf("Receive = %+v; want ignored", d)
			}
			if len(heads.got) != 0 {
				t.Errorf("pushes = %v, want none", heads.got)
			}
		})
	}

	t.Run("GH-39_a_push_without_a_scheduler_is_ignored", func(t *testing.T) {
		w, _, _ := newWebhooks(t)
		if d := receive(t, w, hookIssues, signed(eventPush, pushBody), pushBody); d.Outcome != OutcomeIgnored {
			t.Errorf("Receive = %+v; want ignored", d)
		}
	})

	t.Run("GH-39_an_unreadable_push_is_invalid", func(t *testing.T) {
		w, _, _ := newWebhooks(t)
		heads := &fakeHeads{}
		w.UseHeads(heads)
		if _, err := w.Receive(context.Background(), hookIssues, signed(eventPush, "{"), []byte("{")); !errors.Is(err,
			ErrInvalid) {
			t.Errorf("Receive = %v; want ErrInvalid", err)
		}
		if len(heads.got) != 0 {
			t.Errorf("pushes = %v, want none", heads.got)
		}
	})

	t.Run("GH-39_a_scheduler_that_cannot_take_the_push_fails_the_delivery", func(t *testing.T) {
		w, _, _ := newWebhooks(t)
		errDown := errors.New("scheduler stopped")
		w.UseHeads(&fakeHeads{err: errDown})
		if _, err := w.Receive(context.Background(), hookIssues, signed(eventPush, pushBody), []byte(pushBody)); !errors.Is(
			err, errDown) {
			t.Errorf("Receive = %v; want %v", err, errDown)
		}
	})
}
