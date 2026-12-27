package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	confirmToken = "confirm-secret"
	confirmTitle = "build"
	wrongToken   = "guess"
)

var errDiskGone = errors.New("disk gone")

// confirmEnv serves the owner channel with a confirm token; task t1 of alpha waits in gating.
type confirmEnv struct {
	st      *store.Store
	clk     *clock.Manual
	url     string
	failing atomic.Bool
}

func newConfirmEnv(t *testing.T, token string, opts ...func(*Config)) *confirmEnv {
	t.Helper()
	e := &confirmEnv{clk: clock.NewManual(t0)}
	e.st = storetest.OpenFile(t, storetest.Path(t), e.clk, func(int, string) error {
		if e.failing.Load() {
			return errDiskGone
		}
		return nil
	})
	reg := NewRegistry()
	RegisterBuiltins(reg)
	cfg := Config{Source: e.st, OwnerToken: ownerToken, ConfirmToken: token, QueueToken: queueToken, Clock: e.clk,
		Registry: reg, Projects: fixed(configured), Owner: owner.New(e.st, &recordingDeliverer{}, nil)}
	for _, opt := range opts {
		opt(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e.url = srv.URL
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: confirmTitle, Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "t1", model.TaskGating, "")
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *confirmEnv) owner() *client.Client   { return client.New(e.url, ownerToken, nil) }
func (e *confirmEnv) confirm() *client.Client { return client.New(e.url, confirmToken, nil) }

func (e *confirmEnv) state(t *testing.T) model.TaskState {
	t.Helper()
	task, err := e.st.Task(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	return task.State
}

func (e *confirmEnv) count(t *testing.T, typ model.EventType) int {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

// post sends an empty JSON body with token and returns the status and the decoded error code, when any.
func (e *confirmEnv) post(t *testing.T, path, token string) (int, string, string) {
	t.Helper()
	r := doRequest(t, e.url+path, token)
	var body struct {
		Error wire.Error `json:"error"`
	}
	_ = json.Unmarshal(r.Body, &body)
	return r.StatusCode, body.Error.Code, body.Error.Message
}

// see SCENARIOS OA-68
func TestGoNeedsApproval(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-68_go_answers_202_and_changes_nothing_until_the_confirm_token_approves", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, err := e.owner().RequestGo(ctx, "t1")
		if err != nil {
			t.Fatalf("RequestGo: %v", err)
		}
		if c.Action != "go" || c.Task != "t1" || c.ID == "" || c.ExpiresAt.IsZero() {
			t.Errorf("confirmation = %+v, want a go on t1 with an id and an expiry", c)
		}
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d before the approval, want 0", got)
		}
		if got := e.count(t, model.EventConfirmationRequested); got != 1 {
			t.Errorf("confirmation_requested events = %d, want 1", got)
		}
		list, err := e.owner().Confirmations(ctx)
		if err != nil || len(list.Confirmations) != 1 || list.Confirmations[0].ID != c.ID {
			t.Fatalf("Confirmations = %+v %v, want the pending go", list, err)
		}
		if _, err := e.confirm().Approve(ctx, c.ID); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if got := e.count(t, model.EventOwnerGo); got != 1 {
			t.Errorf("owner_go events = %d after the approval, want 1", got)
		}
	})
	t.Run("OA-68_the_raw_go_answer_is_202_with_the_confirmation_shape", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		r := doRequest(t, e.url+"/api/v1/tasks/t1/go", ownerToken)
		if r.StatusCode != http.StatusAccepted {
			t.Fatalf("status = %d, want 202: %s", r.StatusCode, r.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(r.Body, &got); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{"action", "created", "danger", "dependents", "effects", "expires_at", "id", keyProject,
			"requested_at", "requested_by", keyStatus, keyTask, "task_title", "title", "verb"}, sortedKeys(got)); d != "" {
			t.Errorf("answer keys (-want +got):\n%s", d)
		}
	})
	t.Run("OA-68_cancel_answers_202_and_the_approval_cancels", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, err := e.owner().RequestCancel(ctx, "t1", "", "not needed", false)
		if err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		if c.Action != "cancel" {
			t.Errorf("action = %q, want cancel", c.Action)
		}
		if got := e.state(t); got != model.TaskGating {
			t.Fatalf("state before the approval = %s, want gating", got)
		}
		if _, err := e.confirm().Approve(ctx, c.ID); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if got := e.state(t); got != model.TaskCanceled {
			t.Errorf("state after the approval = %s, want canceled", got)
		}
	})
	t.Run("OA-68_deny_closes_it_and_applies_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, err := e.owner().RequestGo(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.confirm().Deny(ctx, c.ID); err != nil {
			t.Fatalf("Deny: %v", err)
		}
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d, want 0", got)
		}
	})
	t.Run("OA-68_go_keeps_the_conflict_rules", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "x")
		}); err != nil {
			t.Fatal(err)
		}
		if status, _, _ := e.post(t, "/api/v1/tasks/t1/go", ownerToken); status != http.StatusConflict {
			t.Errorf("go on a canceled task = %d, want 409", status)
		}
		if status, _, _ := e.post(t, "/api/v1/tasks/t1/cancel", ownerToken); status != http.StatusConflict {
			t.Errorf("cancel of a canceled task = %d, want 409", status)
		}
		if status, _, _ := e.post(t, "/api/v1/tasks/nope/go", ownerToken); status != http.StatusNotFound {
			t.Errorf("go on an unknown task = %d, want 404", status)
		}
		if got := e.count(t, model.EventConfirmationRequested); got != 0 {
			t.Errorf("confirmation_requested events = %d, want 0", got)
		}
	})
}

// see SCENARIOS OA-69
func TestOwnerTokenCannotApprove(t *testing.T) {
	e := newConfirmEnv(t, confirmToken)
	c, err := e.owner().RequestGo(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"approve", "deny"} {
		path := "/api/v1/confirmations/" + c.ID + "/" + verb
		for _, tc := range []struct{ name, token string }{
			{"none", ""}, {"bad", wrongToken}, {tierOwner, ownerToken}, {tierQueue, queueToken},
		} {
			t.Run("OA-69_"+verb+"_with_the_"+tc.name+"_token_is_401", func(t *testing.T) {
				if status, code, _ := e.post(t, path, tc.token); status != http.StatusUnauthorized || code != wire.CodeUnauthorized {
					t.Errorf("status = %d %q, want 401 unauthorized", status, code)
				}
			})
		}
	}
	t.Run("OA-69_the_confirm_token_opens_no_other_command", func(t *testing.T) {
		if status, _, _ := e.post(t, "/api/v1/tasks/t1/go", confirmToken); status != http.StatusUnauthorized {
			t.Errorf("go with the confirm token = %d, want 401", status)
		}
		if status, _, _ := e.post(t, "/api/v1/tasks/t1/cancel", confirmToken); status != http.StatusUnauthorized {
			t.Errorf("cancel with the confirm token = %d, want 401", status)
		}
	})
	t.Run("OA-69_nothing_was_applied", func(t *testing.T) {
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d, want 0", got)
		}
		if got, err := e.st.Confirmations(context.Background(), model.ConfirmPending); err != nil || len(got) != 1 {
			t.Errorf("pending = %+v %v, want the row still open", got, err)
		}
	})
}

// see SCENARIOS OA-70, OA-71, OA-72
func TestApproveFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-72_a_second_approve_is_409_and_applies_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, _ := e.owner().RequestGo(ctx, "t1")
		if _, err := e.confirm().Approve(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
		if status, code, _ := e.post(t, "/api/v1/confirmations/"+c.ID+"/approve", confirmToken); status != http.StatusConflict ||
			code != wire.CodeConflict {
			t.Errorf("second approve = %d %q, want 409 conflict", status, code)
		}
		if got := e.count(t, model.EventOwnerGo); got != 1 {
			t.Errorf("owner_go events = %d, want 1", got)
		}
	})
	t.Run("OA-70_an_approve_after_the_expiry_is_409_and_applies_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, _ := e.owner().RequestGo(ctx, "t1")
		e.clk.Advance(model.ConfirmationTTL)
		status, code, msg := e.post(t, "/api/v1/confirmations/"+c.ID+"/approve", confirmToken)
		if status != http.StatusConflict || code != wire.CodeConflict || !strings.Contains(msg, "expired") {
			t.Errorf("approve after the expiry = %d %q %q, want 409 conflict naming the expiry", status, code, msg)
		}
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d, want 0", got)
		}
	})
	t.Run("OA-71_an_approve_after_the_task_changed_is_409_and_applies_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, _ := e.owner().RequestGo(ctx, "t1")
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "gone")
		}); err != nil {
			t.Fatal(err)
		}
		if status, code, _ := e.post(t, "/api/v1/confirmations/"+c.ID+"/approve", confirmToken); status != http.StatusConflict ||
			code != wire.CodeConflict {
			t.Errorf("approve of a stale go = %d %q, want 409 conflict", status, code)
		}
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d, want 0", got)
		}
		if got, _ := e.st.Confirmations(ctx, model.ConfirmPending); len(got) != 0 {
			t.Errorf("pending = %+v, want the stale one closed", got)
		}
	})
	t.Run("an_unknown_confirmation_is_404", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		if status, _, _ := e.post(t, "/api/v1/confirmations/cf-9/approve", confirmToken); status != http.StatusNotFound {
			t.Errorf("approve = %d, want 404", status)
		}
	})
}

// see SCENARIOS OA-73
func TestGoFailsClosed(t *testing.T) {
	t.Run("OA-73_an_unset_confirm_token_makes_go_and_cancel_500_and_change_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, "")
		for _, path := range []string{"/api/v1/tasks/t1/go", "/api/v1/tasks/t1/cancel"} {
			status, code, msg := e.post(t, path, ownerToken)
			if status != http.StatusInternalServerError || code != wire.CodeInternal ||
				!strings.Contains(msg, "owner_confirm_token_env") {
				t.Errorf("%s = %d %q %q, want 500 naming owner_confirm_token_env", path, status, code, msg)
			}
		}
		if got := e.state(t); got != model.TaskGating {
			t.Errorf("state = %s, want gating", got)
		}
		if got := e.count(t, model.EventConfirmationRequested) + e.count(t, model.EventOwnerGo) +
			e.count(t, model.EventTaskCancelled); got != 0 {
			t.Errorf("events = %d, want none", got)
		}
	})
	t.Run("OA-73_an_unset_confirm_token_never_matches_an_empty_bearer", func(t *testing.T) {
		e := newConfirmEnv(t, "")
		if status, _, _ := e.post(t, "/api/v1/confirmations/cf-1/approve", ""); status != http.StatusUnauthorized {
			t.Errorf("approve without a token = %d, want 401", status)
		}
	})
	t.Run("OA-73_an_unwritable_store_makes_go_500_and_stores_nothing", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.failing.Store(true)
		if status, _, _ := e.post(t, "/api/v1/tasks/t1/go", ownerToken); status != http.StatusInternalServerError {
			t.Errorf("go on a failing store = %d, want 500", status)
		}
		e.failing.Store(false)
		if got, err := e.st.Confirmations(context.Background(), model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending = %+v %v, want none", got, err)
		}
	})
}

// doRequest posts an empty JSON object to url with the bearer token, when set.
func doRequest(t *testing.T, url, token string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf strings.Builder
	if _, err := io.Copy(&buf, resp.Body); err != nil {
		t.Fatal(err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: []byte(buf.String())}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// see SCENARIOS OA-75
func TestNewRefusesASharedConfirmToken(t *testing.T) {
	for name, set := range map[string]func(*Config){
		tierOwner: func(c *Config) { c.ConfirmToken = ownerToken },
		tierQueue: func(c *Config) { c.ConfirmToken, c.QueueToken = queueToken, queueToken },
	} {
		t.Run("OA-75_the_"+name+"_token", func(t *testing.T) {
			reg := NewRegistry()
			RegisterBuiltins(reg)
			cfg := Config{OwnerToken: ownerToken, Registry: reg}
			set(&cfg)
			if _, err := New(cfg); !errors.Is(err, ErrConfirmTokenShared) {
				t.Errorf("New = %v, want ErrConfirmTokenShared", err)
			}
		})
	}
}

// see SCENARIOS OA-68: the client's Go and Cancel stay callable and answer a pending ack naming the confirmation.
func TestClientGoAndCancelAnswerPending(t *testing.T) {
	ctx := context.Background()
	e := newConfirmEnv(t, confirmToken)
	ack, err := e.owner().Go(ctx, "t1")
	if err != nil || ack.Status != client.StatusPending || !strings.Contains(ack.Detail, "cf-") {
		t.Errorf("Go = %+v %v, want a pending ack naming the confirmation", ack, err)
	}
	ack, err = e.owner().Cancel(ctx, "t1", "", "later")
	if err != nil || ack.Status != client.StatusPending {
		t.Errorf("Cancel = %+v %v, want a pending ack", ack, err)
	}
	if _, err := e.owner().Go(ctx, "nope"); err == nil {
		t.Error("Go on an unknown task: want the error")
	}
	ack, err = e.confirm().Deny(ctx, "cf-1")
	if err != nil || ack.Status != wire.StatusOK {
		t.Errorf("Deny = %+v %v, want ok", ack, err)
	}
}

// send posts body as it is, an empty string as no body, and returns the status, the error and the decoded answer.
func (e *confirmEnv) postRaw(t *testing.T, path, body string) (int, wire.Error, map[string]any) {
	t.Helper()
	var payload io.Reader
	if body != "" {
		payload = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.url+path, payload)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	var failed struct {
		Error wire.Error `json:"error"`
	}
	if err := json.Unmarshal(raw, &failed); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return resp.StatusCode, failed.Error, out
}

// pending returns the one pending confirmation.
func (e *confirmEnv) pending(t *testing.T) model.Confirmation {
	t.Helper()
	cs, err := e.st.Confirmations(context.Background(), model.ConfirmPending)
	if err != nil || len(cs) != 1 {
		t.Fatalf("pending = %+v %v, want one", cs, err)
	}
	return cs[0]
}

const (
	goPath     = "/api/v1/tasks/t1/go"
	cancelPath = "/api/v1/tasks/t1/cancel"
)

// see SCENARIOS UT-3
func TestConfirmAsker(t *testing.T) {
	for _, path := range []string{goPath, cancelPath} {
		t.Run("UT-3 go and cancel store the origin and approves_now of the body "+path, func(t *testing.T) {
			for _, origin := range model.ConfirmOrigins {
				e := newConfirmEnv(t, confirmToken)
				status, _, _ := e.postRaw(t, path, `{"origin":"`+string(origin)+`","approves_now":true,"later":1}`)
				if status != http.StatusAccepted {
					t.Fatalf("status = %d, want 202", status)
				}
				if got := e.pending(t); got.RequestedBy != origin || !got.ApprovesNow {
					t.Errorf("stored %q approves_now %v, want %q true", got.RequestedBy, got.ApprovesNow, origin)
				}
			}
		})
		t.Run("UT-3 no body and a body without origin store api "+path, func(t *testing.T) {
			for _, body := range []string{"", `{}`} {
				e := newConfirmEnv(t, confirmToken)
				if status, _, _ := e.postRaw(t, path, body); status != http.StatusAccepted {
					t.Fatalf("body %q: status = %d, want 202", body, status)
				}
				if got := e.pending(t); got.RequestedBy != model.ConfirmOriginAPI || got.ApprovesNow {
					t.Errorf("body %q: stored %q approves_now %v, want api false", body, got.RequestedBy, got.ApprovesNow)
				}
			}
		})
		t.Run("UT-3 the answer says created true for a new request and false for an identical one while the first is pending "+path,
			func(t *testing.T) {
				e := newConfirmEnv(t, confirmToken)
				_, _, first := e.postRaw(t, path, "")
				_, _, second := e.postRaw(t, path, `{"origin":"web"}`)
				if first["created"] != true || second["created"] != false || first["id"] != second["id"] {
					t.Errorf("answers = %v then %v, want one id, created true then false", first, second)
				}
				list, err := e.owner().Confirmations(context.Background())
				if err != nil || len(list.Confirmations) != 1 || list.Confirmations[0].Created != nil {
					t.Errorf("list = %+v %v, want the row without created", list, err)
				}
			})
		t.Run("UT-3 an unknown origin is 400 and no row and no event is written "+path, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			status, failed, _ := e.postRaw(t, path, `{"origin":"phone"}`)
			want := `origin: "phone" is not one of web, cli, mcp, api`
			if status != http.StatusBadRequest || failed.Code != wire.CodeBadRequest || failed.Message != want {
				t.Errorf("answer = %d %+v, want 400 bad request %q", status, failed, want)
			}
			if got, err := e.st.Confirmations(context.Background(), model.ConfirmPending); err != nil || len(got) != 0 {
				t.Errorf("pending = %+v %v, want none", got, err)
			}
			if got := e.count(t, model.EventConfirmationRequested); got != 0 {
				t.Errorf("confirmation_requested events = %d, want 0", got)
			}
		})
	}
	t.Run("UT-3 a go body that is broken or of a wrong type is 400", func(t *testing.T) {
		for _, body := range []string{`{"origin":`, `{"approves_now":"yes"}`} {
			e := newConfirmEnv(t, confirmToken)
			status, failed, _ := e.postRaw(t, goPath, body)
			if status != http.StatusBadRequest || !strings.Contains(failed.Message, `"approves_now": <bool>} or no body`) {
				t.Errorf("body %q: answer = %d %+v, want 400 naming the shape", body, status, failed)
			}
			if got := e.count(t, model.EventConfirmationRequested); got != 0 {
				t.Errorf("body %q: confirmation_requested events = %d, want 0", body, got)
			}
		}
	})
	t.Run("UT-3 the origin never approves: origin web with approves_now and the owner token alone leaves the task unmerged",
		func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			if status, _, _ := e.postRaw(t, goPath, `{"origin":"web","approves_now":true}`); status != http.StatusAccepted {
				t.Fatalf("status = %d, want 202", status)
			}
			c := e.pending(t)
			if status, _, _ := e.postRaw(t, "/api/v1/confirmations/"+c.ID+"/approve", ""); status != http.StatusUnauthorized {
				t.Errorf("approve with the owner token = %d, want 401", status)
			}
			if got := e.count(t, model.EventOwnerGo); got != 0 {
				t.Errorf("owner_go events = %d, want 0", got)
			}
			if got := e.state(t); got != model.TaskGating {
				t.Errorf("state = %s, want gating", got)
			}
		})
}

// shown reads the snapshot's confirmations by task and action.
func (e *confirmEnv) shown(t *testing.T) (wire.Snapshot, map[string]wire.Confirmation) {
	t.Helper()
	snap, err := e.owner().Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]wire.Confirmation{}
	for _, c := range snap.Confirmations {
		out[c.Task+" "+c.Action] = c
	}
	return snap, out
}

// ask posts a go or cancel from the web UI and returns the confirmation id.
func (e *confirmEnv) ask(t *testing.T, path string) string {
	t.Helper()
	status, failed, out := e.postRaw(t, path, `{"origin":"web"}`)
	id, _ := out["id"].(string)
	if status != http.StatusAccepted || id == "" {
		t.Fatalf("ask %s = %d %+v %v, want 202 with an id", path, status, failed, out)
	}
	return id
}

// withoutWords clears the UT-16 fields, which TestConfirmationsCarryTheirEffects asserts.
func withoutWords(cs []wire.Confirmation) []wire.Confirmation {
	for i := range cs {
		c := &cs[i]
		c.Project, c.TaskTitle, c.PR, c.Title, c.Verb, c.Danger = "", "", 0, "", "", false
		c.Effects, c.Dependents = nil, nil
	}
	return cs
}

// see SCENARIOS UT-4
func TestSnapshotShowsExpiredConfirmations(t *testing.T) {
	expired := model.ConfirmationTTL + time.Minute

	t.Run("UT-4 the snapshot lists a pending row and an expired row with requested_at, requested_by and status", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		goID := e.ask(t, goPath)
		e.clk.Advance(expired)
		cancelID := e.ask(t, cancelPath)
		snap, _ := e.shown(t)
		later := t0.Add(expired)
		want := []wire.Confirmation{
			{ID: cancelID, Action: "cancel", Task: "t1", ExpiresAt: later.Add(model.ConfirmationTTL), RequestedAt: later,
				RequestedBy: string(model.ConfirmOriginWeb), Status: string(model.ConfirmPending), Reason: owner.DefaultCancelReason},
			{ID: goID, Action: "go", Task: "t1", ExpiresAt: t0.Add(model.ConfirmationTTL), RequestedAt: t0,
				RequestedBy: string(model.ConfirmOriginWeb), Status: string(model.ConfirmExpired)},
		}
		if diff := cmp.Diff(want, withoutWords(snap.Confirmations)); diff != "" {
			t.Errorf("confirmations (-want +got):\n%s", diff)
		}
	})

	t.Run("UT-4 an expired row gives no confirm attention, a pending row does", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.ask(t, goPath)
		e.clk.Advance(expired)
		snap, rows := e.shown(t)
		if rows["t1 go"].Status != string(model.ConfirmExpired) {
			t.Fatalf("confirmations = %+v, want the expired go", snap.Confirmations)
		}
		if task := taskOf(t, snap.Tasks, "t1"); task.Attention != nil || task.Stage == wire.StageOwner {
			t.Errorf("t1 attention %+v stage %q, want none outside the owner stage", task.Attention, task.Stage)
		}
		id := e.ask(t, cancelPath)
		snap, _ = e.shown(t)
		task := taskOf(t, snap.Tasks, "t1")
		if task.Attention == nil || task.Attention.Kind != wire.AttentionConfirm || !strings.HasSuffix(task.Attention.Reason, id) {
			t.Errorf("t1 attention = %+v, want confirm for %s", task.Attention, id)
		}
	})

	t.Run("UT-4 with two pending rows the attention names the newest", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.ask(t, goPath)
		e.clk.Advance(time.Minute)
		id := e.ask(t, cancelPath)
		snap, _ := e.shown(t)
		if a := taskOf(t, snap.Tasks, "t1").Attention; a == nil || !strings.HasSuffix(a.Reason, id) {
			t.Errorf("t1 attention = %+v, want the newest %s", a, id)
		}
	})

	t.Run("UT-4 after 24 h and after a newer request the expired row is gone", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		old := e.ask(t, goPath)
		e.clk.Advance(expired)
		if _, rows := e.shown(t); rows["t1 go"].ID != old {
			t.Fatalf("confirmations = %+v, want the expired %s", rows, old)
		}
		newer := e.ask(t, goPath)
		if snap, _ := e.shown(t); len(snap.Confirmations) != 1 || snap.Confirmations[0].ID != newer {
			t.Errorf("confirmations = %+v, want only the newer %s", snap.Confirmations, newer)
		}
		e.clk.Advance(model.ConfirmationTTL + model.ConfirmationShown - time.Minute)
		if _, rows := e.shown(t); rows["t1 go"].ID != newer {
			t.Fatalf("confirmations = %+v, want %s just inside 24 h", rows, newer)
		}
		cancel := e.ask(t, cancelPath)
		e.clk.Advance(time.Minute)
		if snap, _ := e.shown(t); len(snap.Confirmations) != 1 || snap.Confirmations[0].ID != cancel {
			t.Errorf("confirmations = %+v, want only the pending %s at 24 h", snap.Confirmations, cancel)
		}
	})

	t.Run("UT-4 the pending list holds no expired row", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.ask(t, goPath)
		e.clk.Advance(expired)
		id := e.ask(t, cancelPath)
		list, err := e.owner().Confirmations(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		later := t0.Add(expired)
		want := []wire.Confirmation{{ID: id, Action: "cancel", Task: "t1", ExpiresAt: later.Add(model.ConfirmationTTL),
			RequestedAt: later, RequestedBy: string(model.ConfirmOriginWeb), Status: string(model.ConfirmPending),
			Reason: owner.DefaultCancelReason}}
		if diff := cmp.Diff(want, withoutWords(list.Confirmations)); diff != "" {
			t.Errorf("pending list (-want +got):\n%s", diff)
		}
	})

	t.Run("UT-4 an unreadable confirmations read fails the snapshot with 500", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: unreadableShown{e.st}, OwnerToken: ownerToken, QueueToken: queueToken, Clock: e.clk,
			Registry: reg, Projects: fixed(configured)})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		_, err = client.New(srv.URL, ownerToken, nil).Snapshot(context.Background())
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError {
			t.Errorf("snapshot error = %v, want a 500", err)
		}
	})
}

// unreadableShown is a store whose shown confirmations cannot be read.
type unreadableShown struct{ *store.Store }

func (unreadableShown) ShownConfirmations(context.Context, time.Time) ([]model.Confirmation, error) {
	return nil, errDiskGone
}
