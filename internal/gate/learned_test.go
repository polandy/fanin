package gate_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const learnedBody = "Adds a lint rule.\n\n## Learned\n- Cause: lint\n- Prevention: a lint rule\n" +
	"- Expected effect: lint count drops below 5 per window\n\nLearned-Cause: lint"

func learnedPR(body string) forge.PR {
	pr := openPR()
	pr.Body = body
	return pr
}

func learnedTarget() gate.Target {
	tg := githubTarget()
	tg.Learned = "lint"
	return tg
}

// see SCENARIOS LR-8
func TestLearnedGuard(t *testing.T) {
	t.Run("LR-8_a_full_body_keeps_the_verdict", func(t *testing.T) {
		res, err := gate.Read(context.Background(), answer(learnedPR(learnedBody)), learnedTarget())
		if err != nil || res.Verdict != gate.Green {
			t.Errorf("Read = %+v, %v; want GREEN", res, err)
		}
	})
	t.Run("LR-8_a_missing_trailer_is_RED", func(t *testing.T) {
		body := strings.TrimSuffix(learnedBody, "\n\nLearned-Cause: lint")
		res, err := gate.Read(context.Background(), answer(learnedPR(body)), learnedTarget())
		if err != nil || res.Verdict != gate.Red || res.Cause != gate.CauseLearned || res.Head != headSHA {
			t.Fatalf("Read = %+v, %v; want RED %s on %s", res, err, gate.CauseLearned, headSHA)
		}
		if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], "Learned-Cause: lint") {
			t.Errorf("reasons = %q, want one naming the trailer", res.Reasons)
		}
	})
	t.Run("LR-8_a_missing_section_is_RED", func(t *testing.T) {
		res, err := gate.Read(context.Background(), answer(learnedPR("Adds a rule.\n\nLearned-Cause: lint")), learnedTarget())
		if err != nil || res.Cause != gate.CauseLearned || !strings.Contains(res.Reasons[0], "## Learned") {
			t.Errorf("Read = %+v, %v; want RED naming the section", res, err)
		}
	})
	t.Run("LR-8_an_unreadable_body_is_an_error_never_a_verdict", func(t *testing.T) {
		f := &fakeForge{reads: []read{{pr: learnedPR("")}, {err: errBroken}}}
		if _, err := gate.Read(context.Background(), f, learnedTarget()); !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Read err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("LR-8_a_red_CI_is_not_read_again", func(t *testing.T) {
		f := answer(learnedPR(""))
		f.reads[0].pr.Checks = []forge.Check{check("ci", forge.CheckFailure, 0)}
		res, err := gate.Read(context.Background(), f, learnedTarget())
		if err != nil || res.Cause == gate.CauseLearned || f.prCalls != 1 {
			t.Errorf("Read = %+v, %v after %d PR reads; want the CI red and one read", res, err, f.prCalls)
		}
	})
	t.Run("LR-8_no_learn_task_reads_once", func(t *testing.T) {
		f := answer(learnedPR(""))
		res, err := gate.Read(context.Background(), f, githubTarget())
		if err != nil || res.Verdict != gate.Green || f.prCalls != 1 {
			t.Errorf("Read = %+v, %v after %d PR reads; want GREEN after one", res, err, f.prCalls)
		}
	})
}
