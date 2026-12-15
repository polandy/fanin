package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
)

const (
	fakeConfirm   = "confirm-secret"
	fakeOwner     = "owner-secret"
	pendingGo     = `{"id":"cf-1","action":"go","task":"a1","expires_at":"2026-12-15T10:15:00Z"}`
	pendingCancel = `{"id":"cf-2","action":"cancel","task":"a1","expires_at":"2026-12-15T10:15:00Z","cascade":true}`
	okAck         = `{"status":"ok","detail":"approved and applied"}`
	deniedAck     = `{"status":"ok","detail":"denied, nothing applied"}`
	closedErr     = `{"error":{"code":"conflict","message":"confirmation cf-9 is no longer pending (approved)"}}`
)

// fakeReply is one canned answer of the fake daemon.
type fakeReply struct {
	status int
	body   string
}

// confirmDaemon is a fake fanind: it records each request as "METHOD path token" and answers from replies.
type confirmDaemon struct {
	mu      sync.Mutex
	got     []string
	replies map[string]fakeReply
}

func newConfirmDaemon(t *testing.T, replies map[string]fakeReply) (*confirmDaemon, string) {
	t.Helper()
	d := &confirmDaemon{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		d.mu.Lock()
		d.got = append(d.got, key+" "+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		d.mu.Unlock()
		rep, ok := d.replies[key]
		if !ok {
			rep = fakeReply{http.StatusNotFound, `{"error":{"code":"not_found","message":"no route"}}`}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	t.Cleanup(srv.Close)
	return d, srv.URL
}

// see SCENARIOS OA-76, OA-77
func TestOA76ConfirmFlowCommands(t *testing.T) {
	goPath, cancelPath := "POST /api/v1/tasks/a1/go", "POST /api/v1/tasks/a1/cancel"
	approve, deny := "POST /api/v1/confirmations/cf-1/approve", "POST /api/v1/confirmations/cf-1/deny"
	replies := map[string]fakeReply{
		goPath:                                    {http.StatusAccepted, pendingGo},
		cancelPath:                                {http.StatusAccepted, pendingCancel},
		approve:                                   {http.StatusOK, okAck},
		"POST /api/v1/confirmations/cf-2/approve": {http.StatusOK, okAck},
		deny:                                      {http.StatusOK, deniedAck},
		"POST /api/v1/confirmations/cf-9/approve": {http.StatusConflict, closedErr},
	}
	tests := []struct {
		name     string
		args     []string
		confirm  bool
		wantCode int
		want     []string
		sent     []string
	}{
		{name: "OA-76_go_requests_and_prints_the_pending_id", args: []string{"go", "a1"}, wantCode: cli.ExitOK,
			want: []string{"a1: go waits for the owner's confirmation cf-1", "fanin confirm cf-1", "fanin deny cf-1", "2026-12-15T10:15:00Z"},
			sent: []string{goPath + " " + fakeOwner}},
		{name: "OA-76_go_needs_no_confirm_token_to_request", args: []string{"go", "a1"}, confirm: true, wantCode: cli.ExitOK,
			want: []string{"cf-1"}, sent: []string{goPath + " " + fakeOwner}},
		{name: "OA-76_task_cancel_requests_and_prints_the_pending_id", args: []string{"task", "cancel", "a1", "--cascade"},
			wantCode: cli.ExitOK, want: []string{"a1: cancel waits for the owner's confirmation cf-2", "fanin confirm cf-2"},
			sent: []string{cancelPath + " " + fakeOwner}},
		{name: "OA-76_confirm_approves_with_the_confirm_token", args: []string{"confirm", "cf-1"}, confirm: true,
			wantCode: cli.ExitOK, want: []string{"cf-1: approved and applied"}, sent: []string{approve + " " + fakeConfirm}},
		{name: "OA-76_deny_denies_with_the_confirm_token", args: []string{"deny", "cf-1"}, confirm: true,
			wantCode: cli.ExitOK, want: []string{"cf-1: denied, nothing applied"}, sent: []string{deny + " " + fakeConfirm}},
		{name: "OA-76_confirm_of_a_closed_one_shows_the_daemon_message", args: []string{"confirm", "cf-9"}, confirm: true,
			wantCode: cli.ExitError, want: []string{"no longer pending"}, sent: []string{"POST /api/v1/confirmations/cf-9/approve " + fakeConfirm}},
		{name: "OA-77_confirm_without_the_token_names_the_variable", args: []string{"confirm", "cf-1"},
			wantCode: cli.ExitUsage, want: []string{envConfirmToken}},
		{name: "OA-77_deny_without_the_token_names_the_variable", args: []string{"deny", "cf-1"},
			wantCode: cli.ExitUsage, want: []string{envConfirmToken}},
		{name: "OA-77_confirm_needs_one_id", args: []string{"confirm"}, confirm: true, wantCode: cli.ExitUsage,
			want: []string{"fanin confirm <id>"}},
		{name: "OA-77_go_confirm_without_the_token_prints_the_fix_and_requests_nothing", args: []string{"go", "a1", "--confirm"},
			wantCode: cli.ExitUsage, want: []string{envConfirmToken, "export"}},
		{name: "OA-77_cancel_confirm_without_the_token_requests_nothing", args: []string{"task", "cancel", "a1", "--confirm"},
			wantCode: cli.ExitUsage, want: []string{envConfirmToken}},
		{name: "OA-77_go_confirm_requests_and_approves", args: []string{"go", "a1", "--confirm"}, confirm: true,
			wantCode: cli.ExitOK, want: []string{"a1: go approved and applied (cf-1)"},
			sent: []string{goPath + " " + fakeOwner, approve + " " + fakeConfirm}},
		{name: "OA-77_go_confirm_before_the_task_requests_and_approves", args: []string{"go", "--confirm", "a1"}, confirm: true,
			wantCode: cli.ExitOK, want: []string{"approved"}, sent: []string{goPath + " " + fakeOwner, approve + " " + fakeConfirm}},
		{name: "OA-77_cancel_confirm_requests_and_approves", args: []string{"task", "cancel", "a1", "--cascade", "--confirm"},
			confirm: true, wantCode: cli.ExitOK, want: []string{"a1: cancel approved and applied (cf-2)"},
			sent: []string{cancelPath + " " + fakeOwner, "POST /api/v1/confirmations/cf-2/approve " + fakeConfirm}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, url := newConfirmDaemon(t, replies)
			env := map[string]string{envURL: url, envToken: fakeOwner}
			if tc.confirm {
				env[envConfirmToken] = fakeConfirm
			}
			code, out, errOut := runArgs(t, defaultRegistry, env, tc.args...)
			text := out + errOut
			if code != tc.wantCode {
				t.Errorf("exit %d, want %d; output %q", code, tc.wantCode, text)
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("output %q, want it to contain %q", text, w)
				}
			}
			if strings.Contains(text, fakeConfirm) {
				t.Errorf("output %q prints the confirm token", text)
			}
			if diff := cmp.Diff(tc.sent, d.got); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS OA-77
func TestOA77ConfirmNeedsTheDaemonURL(t *testing.T) {
	code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envConfirmToken: fakeConfirm}, "confirm", "cf-1")
	if code != cli.ExitUsage || !strings.Contains(out+errOut, envURL) {
		t.Errorf("exit %d, output %q; want a usage error naming %s", code, out+errOut, envURL)
	}
}

// see SCENARIOS OA-77
func TestOA77GoConfirmKeepsTheIDWhenTheApprovalFails(t *testing.T) {
	d, url := newConfirmDaemon(t, map[string]fakeReply{
		"POST /api/v1/tasks/a1/go":                {http.StatusAccepted, pendingGo},
		"POST /api/v1/confirmations/cf-1/approve": {http.StatusConflict, closedErr},
	})
	code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url, envToken: fakeOwner, envConfirmToken: fakeConfirm},
		"go", "a1", "--confirm")
	if code != cli.ExitError || !strings.Contains(out+errOut, "cf-1") || !strings.Contains(out+errOut, "no longer pending") {
		t.Errorf("exit %d, output %q; want exit 1 naming cf-1 and the daemon's message", code, out+errOut)
	}
	if len(d.got) != 2 {
		t.Errorf("requests %v, want the go and the approve", d.got)
	}
}
