package sched

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ownPR is the open PR of the run's branch, already at the pushed head.
var ownPR = forge.PR{Number: prNumber, HeadBranch: rhBranch, HeadSHA: rhSHA}

// deliverText delivers title and body for the unmoved rhBranch with f as the forge.
func deliverText(t *testing.T, f *rhForge, title, body string) (faninmcp.PushAnswer, error) {
	t.Helper()
	h := newRHDelivery(t, f)
	h.expectRemotePush(testutil.Reply{Stderr: "Everything up-to-date"})
	req := rhRequest(rhProject())
	req.Title, req.Body = title, body
	got, err := h.d.Deliver(t.Context(), req)
	h.local.Done()
	return got, err
}

// see SCENARIOS RH-43
func TestRH43PushSetsTheTextOfTheReusedPR(t *testing.T) {
	for _, tc := range []struct {
		name, title, body string
		want              []rhText
	}{
		{"body_and_title", rhTitle, rhBody, []rhText{{prNumber, rhTitle, rhBody}}},
		{"body_alone_keeps_the_title", "", rhBody, []rhText{{prNumber, "", rhBody}}},
		{"title_alone_changes_nothing", rhTitle, "", nil},
		{"blank_body_changes_nothing", rhTitle, " \n", nil},
		{"no_text_changes_nothing", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rhForge{open: []forge.PR{ownPR}, body: "Old text."}
			got, err := deliverText(t, f, tc.title, tc.body)
			if err != nil {
				t.Fatalf("Deliver: %v", err)
			}
			want := faninmcp.PushAnswer{Pushed: rhSHA, PR: prNumber, URL: rhURL, Updated: tc.want != nil}
			if got != want {
				t.Errorf("answer = %+v, want %+v", got, want)
			}
			if diff := cmp.Diff(tc.want, f.texts); diff != "" {
				t.Errorf("texts (-want +got):\n%s", diff)
			}
			if len(f.opened) != 0 {
				t.Errorf("opened %+v, want none", f.opened)
			}
		})
	}
}

// see SCENARIOS RH-43
func TestRH43FailedTextUpdateIsAnError(t *testing.T) {
	boom := errors.New("boom")
	for name, f := range map[string]*rhForge{
		"body_unreadable": {prErr: boom},
		"update_refused":  {textErr: boom},
	} {
		t.Run(name, func(t *testing.T) {
			f.open = []forge.PR{ownPR}
			got, err := deliverText(t, f, rhTitle, rhBody)
			if !errors.Is(err, boom) || got != (faninmcp.PushAnswer{}) {
				t.Fatalf("Deliver = %+v, %v; want no answer and the cause", got, err)
			}
			for _, want := range []string{"text of PR #42", "call " + PushToolName + " again"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want %q in it", err, want)
				}
			}
			if f.prErr != nil && len(f.texts) != 0 {
				t.Errorf("texts = %+v after an unreadable body, want none", f.texts)
			}
		})
	}
}

// see SCENARIOS RH-44
func TestRH44TextUpdateKeepsFanindsLines(t *testing.T) {
	pushed := PushPRBody(rhRequest(rhProject()))
	oc := OCPRBody(config.Project{ReviewKind: config.ReviewKindOpencode})
	trailers := "Text.\n\nLearned-Cause: lint"
	for _, tc := range []struct{ name, live, body, want string }{
		{"push_line", pushed, trailers, pushed + "\n\n" + trailers},
		{"opencode_line_of_a_web_edit", oc + "\r\n\r\nOld.\r\n", rhBody, oc + "\n\n" + rhBody},
		{"gitea_footer", "- feat: x\n\n" + forge.Footer, rhBody, forge.Footer + "\n\n" + rhBody},
		{"every_line_once", pushed + "\n" + pushed + "\n\n" + forge.Footer, rhBody,
			pushed + "\n" + forge.Footer + "\n\n" + rhBody},
		{"a_line_the_worker_kept_is_not_doubled", pushed + "\n\nOld.", rhBody + "\n\n" + pushed, rhBody + "\n\n" + pushed},
		{"worker_text_is_replaced", "Pushed by hand.\nOpened by fanin. Not really.", rhBody, rhBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &rhForge{open: []forge.PR{ownPR}, body: tc.live}
			if _, err := deliverText(t, f, "", tc.body); err != nil {
				t.Fatalf("Deliver: %v", err)
			}
			if diff := cmp.Diff([]rhText{{PR: prNumber, Body: tc.want}}, f.texts); diff != "" {
				t.Errorf("texts (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS RH-45
func TestRH45OnlyTheRunsOwnPRIsTouched(t *testing.T) {
	fork := forge.PR{Number: 7, HeadBranch: rhBranch, Fork: true}
	other := forge.PR{Number: 8, HeadBranch: "feat/other"}
	t.Run("the_own_pr_among_others", func(t *testing.T) {
		f := &rhForge{open: []forge.PR{fork, other, ownPR}}
		got, err := deliverText(t, f, "", rhBody)
		if err != nil || got.PR != prNumber {
			t.Fatalf("Deliver = %+v, %v; want PR %d", got, err, prNumber)
		}
		if diff := cmp.Diff([]rhText{{PR: prNumber, Body: rhBody}}, f.texts); diff != "" {
			t.Errorf("texts (-want +got):\n%s", diff)
		}
	})
	t.Run("no_own_pr_opens_one", func(t *testing.T) {
		f := &rhForge{open: []forge.PR{fork, other}}
		got, err := deliverText(t, f, rhTitle, rhBody)
		if err != nil || !got.Opened || got.Updated || len(f.opened) != 1 || len(f.texts) != 0 {
			t.Errorf("Deliver = %+v, %v, opened %d, texts %+v; want one opened PR and no update", got, err,
				len(f.opened), f.texts)
		}
	})
}

// see SCENARIOS RH-46
func TestRH46WorkersAreToldHowToCorrectThePRText(t *testing.T) {
	for name, text := range map[string]string{"remote note": RemotePromptNote, "description hint": DescriptionHint} {
		for _, want := range []string{PushToolName, "whole new body"} {
			if !strings.Contains(text, want) {
				t.Errorf("RH-46: %s %q lacks %q", name, text, want)
			}
		}
	}
}
