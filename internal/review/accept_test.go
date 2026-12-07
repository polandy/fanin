package review_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
)

// see SCENARIOS OC-50
func TestAccept(t *testing.T) {
	t.Run("OC-50_a_failed_post_is_an_error_naming_the_head", func(t *testing.T) {
		f := &fakeForge{postErr: errors.New("502 bad gateway")}
		err := review.Accept(t.Context(), f, "o/alpha", "h1")
		if !errors.Is(err, f.postErr) {
			t.Fatalf("Accept = %v, want the post error", err)
		}
		if len(f.statuses) != 0 {
			t.Errorf("statuses = %+v, want none", f.statuses)
		}
	})
	t.Run("OC-50_posts_fanin_review_success_on_the_head", func(t *testing.T) {
		f := &fakeForge{}
		if err := review.Accept(t.Context(), f, "o/alpha", "h1"); err != nil {
			t.Fatal(err)
		}
		want := []forge.Status{{Repo: "o/alpha", SHA: "h1", Context: gate.ReviewContext, State: forge.StatusSuccess,
			Description: review.AcceptText}}
		if d := cmp.Diff(want, f.statuses); d != "" {
			t.Errorf("statuses (-want +got):\n%s", d)
		}
	})
}
