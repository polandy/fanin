package sched

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// see SCENARIOS AW-73
func TestPushNamesMissingDecisions(t *testing.T) {
	var logs bytes.Buffer
	for _, tc := range []struct {
		name    string
		dec     DecisionReader
		want    string
		wantLog string
	}{
		{"a_missing_item_is_named_and_the_push_goes_through", &fakeDecisions{missing: []string{decisionItem}}, decisionItem, ""},
		{"a_complete_description_names_nothing", &fakeDecisions{}, "", ""},
		{"a_failing_forge_names_nothing_and_warns", &fakeDecisions{err: errDecisionsRead}, "", "rate limited"},
		{"no_reader_names_nothing", nil, "", ""},
	} {
		t.Run("AW-73_"+tc.name, func(t *testing.T) {
			logs.Reset()
			p, err := NewPusher(pusherDeps(t, PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Deliverer: okDeliverer(),
				Guard: &fakeGuard{}, Heads: &fakeHeads{branch: pushRunBr, sha: pushSHA}, Decisions: tc.dec,
				Log:    slog.New(slog.NewTextHandler(&logs, nil)),
				Config: config.Config{Projects: []config.Project{{Name: pushProj, Base: pushBaseBr}}}}))
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
			if err != nil || got.PR != okDeliverer().res.PR {
				t.Fatalf("Push = %+v, %v; want the push through", got, err)
			}
			if named := strings.Contains(got.Text(), decisionItem); named != (tc.want != "") || (got.Missing != "") != (tc.want != "") {
				t.Errorf("answer = %+v; item named = %v, want %v", got, named, tc.want != "")
			}
			if tc.want != "" && !strings.Contains(got.Text(), "fanin_push") {
				t.Errorf("text = %q, want the instruction of the refusal", got.Text())
			}
			if tc.wantLog != "" && !strings.Contains(logs.String(), tc.wantLog) {
				t.Errorf("log = %q, want the warning with %q", logs.String(), tc.wantLog)
			}
		})
	}
}

var _ DecisionReader = (*fakeDecisions)(nil)
