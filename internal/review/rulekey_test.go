package review_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS LR-23
func TestLRRuleKeyNormalise(t *testing.T) {
	long := strings.Repeat("a", 60)
	cases := []struct{ name, in, want string }{
		{"spaces_and_slash", "Test First / Order", "test-first-order"},
		{"sixty_characters", long, long[:40]},
		{"punctuation_only", "?!./", "unkeyed"},
		{"already_normal", "test-names", "test-names"},
		{"outer_runs_and_non_ascii", " _Über  QL-1_ ", "ber-ql-1"},
		{"cut_leaves_no_trailing_dash", strings.Repeat("b", 39) + " tail", strings.Repeat("b", 39)},
	}
	for _, tc := range cases {
		t.Run("LR-23_"+tc.name, func(t *testing.T) {
			if got := review.NormaliseRuleKey(tc.in); got != tc.want {
				t.Errorf("NormaliseRuleKey(%q) = %q, want %q", tc.in, got, tc.want)
			}
			got, err := review.ParseFindings(commentWith(fmt.Sprintf(
				`[{"rule":%q,"layer":%q,"path":"a.go","severity":"minor"}]`, tc.in, model.AllLayers[0])))
			if err != nil {
				t.Fatalf("ParseFindings: %v", err)
			}
			if len(got) != 1 || got[0].Rule != tc.want {
				t.Errorf("ParseFindings = %+v, want the rule %q", got, tc.want)
			}
		})
	}
}

const knownKeysHeader = "Known rule keys of this project; reuse one when it fits, write a new key only for a new rule"

// promptWithKeys is the prompt of a review of a request that carries keys.
func promptWithKeys(t *testing.T, keys []review.RuleKey) string {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	f := newForge(nil, []forge.Comment{comment(9, readyBody)})
	req := request()
	req.KnownKeys = keys
	if _, err := newSetup(rr, f).reviewer().Review(context.Background(), req); err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	return promptOf(t, rr, 0)
}

// see SCENARIOS LR-21
func TestLRKnownKeysBlock(t *testing.T) {
	t.Run("LR-21_exact_block_before_the_worker_report", func(t *testing.T) {
		prompt := promptWithKeys(t, []review.RuleKey{
			{Key: "test-first-order", Layer: model.AllLayers[0]}, {Key: "old\nKey", Layer: model.AllLayers[1]}})
		want := fmt.Sprintf("\n## %s\n\n- test-first-order (%s)\n- old Key (%s)\n\n## %s\n",
			knownKeysHeader, model.AllLayers[0], model.AllLayers[1], claimsHeader)
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	})
	t.Run("LR-21_capped_at_2000_bytes_by_whole_lines", func(t *testing.T) {
		var keys []review.RuleKey
		for i := range 40 {
			keys = append(keys, review.RuleKey{Key: fmt.Sprintf("%040d", i), Layer: model.AllLayers[0]})
		}
		prompt := promptWithKeys(t, keys)
		from, to := strings.Index(prompt, "\n## "+knownKeysHeader), strings.Index(prompt, "\n## "+claimsHeader)
		if from < 0 || to < from {
			t.Fatalf("no block before the worker's report:\n%s", prompt)
		}
		block := prompt[from:to]
		line := len(fmt.Sprintf("- %040d (%s)\n", 0, model.AllLayers[0]))
		if len(block) > 2000 || len(block)+line <= 2000 {
			t.Errorf("block is %d bytes, want at most 2000 with no room for one more %d-byte line", len(block), line)
		}
		if !strings.HasSuffix(block, fmt.Sprintf("(%s)\n", model.AllLayers[0])) {
			t.Errorf("block ends in a cut line:\n%s", block)
		}
	})
	t.Run("LR-22_no_keys_no_block", func(t *testing.T) {
		prompt := promptWithKeys(t, nil)
		if strings.Contains(prompt, knownKeysHeader) || !strings.Contains(prompt, claimsHeader) {
			t.Errorf("want a prompt with the report and without a key block:\n%s", prompt)
		}
	})
}
