package api

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

const (
	foreignSite  = "cross-site"
	snapshotPath = "/api/v1/snapshot"
)

// send posts body to path with the given bearer token, cookies and Sec-Fetch-Site.
func (e *confirmEnv) send(t *testing.T, path, token, body, site string, cookies ...*http.Cookie) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if site != "" {
		req.Header.Set(secFetchSite, site)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: b}
}

// unlock posts the confirm token to the confirm session route as the signed-in owner and returns the cookie.
func (e *confirmEnv) unlock(t *testing.T, token string) (reply, *http.Cookie) {
	t.Helper()
	body, err := json.Marshal(wire.ConfirmSessionRequest{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	r := e.send(t, ConfirmSessionPath, ownerToken, string(body), secFetchSameOrigin)
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name == ConfirmCookie {
			return r, c
		}
	}
	return r, nil
}

func (e *confirmEnv) requestGo(t *testing.T) wire.Confirmation {
	t.Helper()
	c, err := e.owner().RequestGo(context.Background(), "t1")
	if err != nil {
		t.Fatalf("RequestGo: %v", err)
	}
	return c
}

// see SCENARIOS OA-79
func TestOA79ConfirmSessionCookie(t *testing.T) {
	t.Run("OA-79_the_right_token_sets_an_http_only_strict_cookie_that_approves_from_the_ui", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c := e.requestGo(t)
		r, cookie := e.unlock(t, confirmToken)
		if r.StatusCode != http.StatusOK || cookie == nil {
			t.Fatalf("unlock = %d %s, want 200 with the %s cookie", r.StatusCode, r.Body, ConfirmCookie)
		}
		if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != confirmCookiePath ||
			cookie.MaxAge != int(ConfirmSessionTTL/time.Second) {
			t.Errorf("cookie = %+v, want HttpOnly, SameSite=Strict, Path=%s, MaxAge %s", cookie, confirmCookiePath, ConfirmSessionTTL)
		}
		if strings.Contains(cookie.Value, confirmToken) || strings.Contains(string(r.Body), confirmToken) {
			t.Errorf("the answer carries the confirm token: cookie %q body %s", cookie.Value, r.Body)
		}
		if got := e.send(t, "/api/v1/confirmations/"+c.ID+"/approve", "", "{}", secFetchSameOrigin, cookie); got.StatusCode != http.StatusOK {
			t.Fatalf("approve with the cookie = %d %s, want 200", got.StatusCode, got.Body)
		}
		if got := e.count(t, model.EventOwnerGo); got != 1 {
			t.Errorf("owner_go events = %d, want 1", got)
		}
	})
	t.Run("OA-79_a_wrong_token_is_401_and_sets_no_cookie", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		for _, tok := range []string{wrongToken, ownerToken, ""} {
			r, cookie := e.unlock(t, tok)
			if r.StatusCode != http.StatusUnauthorized || cookie != nil {
				t.Errorf("unlock with %q = %d cookie %v, want 401 and no cookie", tok, r.StatusCode, cookie)
			}
		}
	})
	t.Run("OA-79_a_body_that_is_no_json_is_400_and_sets_no_cookie", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		r := e.send(t, ConfirmSessionPath, ownerToken, "token=x", secFetchSameOrigin)
		if r.StatusCode != http.StatusBadRequest || len(r.Header.Values("Set-Cookie")) != 0 {
			t.Errorf("unlock with a form body = %d %v, want 400 and no cookie", r.StatusCode, r.Header.Values("Set-Cookie"))
		}
	})
	t.Run("OA-79_unlock_needs_the_owner", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		body, _ := json.Marshal(wire.ConfirmSessionRequest{Token: confirmToken})
		if r := e.send(t, ConfirmSessionPath, "", string(body), secFetchSameOrigin); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("unlock without the owner = %d, want 401", r.StatusCode)
		}
	})
	t.Run("OA-79_without_a_confirm_token_unlock_fails_closed", func(t *testing.T) {
		e := newConfirmEnv(t, "")
		r, cookie := e.unlock(t, "")
		if r.StatusCode != http.StatusInternalServerError || cookie != nil {
			t.Errorf("unlock without a configured token = %d cookie %v, want 500 and no cookie", r.StatusCode, cookie)
		}
	})
	t.Run("OA-79_the_cookie_does_not_approve_cross_site_or_beside_another_bearer", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c := e.requestGo(t)
		_, cookie := e.unlock(t, confirmToken)
		path := "/api/v1/confirmations/" + c.ID + "/approve"
		if got := e.send(t, path, "", "{}", foreignSite, cookie); got.StatusCode != http.StatusForbidden {
			t.Errorf("cross-site approve = %d, want 403", got.StatusCode)
		}
		if got := e.send(t, path, ownerToken, "{}", secFetchSameOrigin, cookie); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("approve with the owner bearer and the cookie = %d, want 401", got.StatusCode)
		}
		if got := e.count(t, model.EventOwnerGo); got != 0 {
			t.Errorf("owner_go events = %d, want 0", got)
		}
	})
	t.Run("OA-79_a_cookie_signed_with_the_owner_token_key_or_expired_is_refused", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c := e.requestGo(t)
		now := e.clk.Now()
		ownerSigned := &Server{sessionKey: sessionKey(ownerToken)}
		forged := &http.Cookie{Name: ConfirmCookie, Value: sealWith(ownerSigned.sessionKey, sealConfirm,
			confirmSession{Issued: now.Unix(), Expires: now.Add(time.Hour).Unix()})}
		path := "/api/v1/confirmations/" + c.ID + "/approve"
		if got := e.send(t, path, "", "{}", secFetchSameOrigin, forged); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("approve with a cookie signed by the owner token's key = %d, want 401", got.StatusCode)
		}
		_, cookie := e.unlock(t, confirmToken)
		e.clk.Advance(ConfirmSessionTTL)
		if got := e.send(t, path, "", "{}", secFetchSameOrigin, cookie); got.StatusCode != http.StatusUnauthorized {
			t.Errorf("approve with an expired cookie = %d, want 401", got.StatusCode)
		}
	})
	t.Run("OA-79_sign_out_drops_the_cookie", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		r := e.send(t, LogoutPath, "", "", secFetchSameOrigin)
		var dropped bool
		for _, c := range (&http.Response{Header: r.Header}).Cookies() {
			dropped = dropped || (c.Name == ConfirmCookie && c.MaxAge < 0 && c.Path == confirmCookiePath)
		}
		if !dropped {
			t.Errorf("logout cookies %v, want %s dropped on %s", r.Header.Values("Set-Cookie"), ConfirmCookie, confirmCookiePath)
		}
	})
}

// see SCENARIOS OA-80
func TestOA80NoAssetOrSnapshotCarriesTheConfirmToken(t *testing.T) {
	e := newConfirmEnv(t, confirmToken)
	e.requestGo(t)
	if _, cookie := e.unlock(t, confirmToken); cookie == nil {
		t.Fatal("unlock gave no cookie")
	}
	files, err := fs.Sub(webFS, "web")
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{snapshotPath, confirmCookiePath, "/api/v1/whoami", uiPath}
	if err := fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, uiPath+p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, e.url+p, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %v", p, resp.StatusCode, err)
		}
		if strings.Contains(string(b), confirmToken) {
			t.Errorf("GET %s carries the confirm token", p)
		}
	}
}

// see SCENARIOS UI-37
func TestUI37SnapshotListsThePendingConfirmations(t *testing.T) {
	e := newConfirmEnv(t, confirmToken)
	read := func() wire.Snapshot {
		t.Helper()
		snap, err := e.owner().Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	if got := read().Confirmations; len(got) != 0 {
		t.Fatalf("confirmations before a go = %+v, want none", got)
	}
	c, err := e.owner().RequestCancel(context.Background(), "t1", "", "obsolete", true)
	if err != nil {
		t.Fatal(err)
	}
	snap := read()
	if len(snap.Confirmations) != 1 || snap.Confirmations[0].ID != c.ID || !snap.Confirmations[0].Cascade ||
		snap.Confirmations[0].Reason != "obsolete" {
		t.Fatalf("confirmations = %+v, want the pending cascade cancel %s", snap.Confirmations, c.ID)
	}
	var task wire.Task
	for _, x := range snap.Tasks {
		if x.ID == "t1" {
			task = x
		}
	}
	if task.Attention == nil || task.Attention.Kind != wire.AttentionConfirm || !task.Attention.Owner || task.Stage != wire.StageOwner {
		t.Errorf("t1 attention %+v stage %q, want confirm, owner, stage owner", task.Attention, task.Stage)
	}
	if _, err := e.confirm().Deny(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	if got := read().Confirmations; len(got) != 0 {
		t.Errorf("confirmations after the deny = %+v, want none", got)
	}
}

// read gets path with the given bearer token and cookies.
func (e *confirmEnv) read(t *testing.T, path, token string, cookies ...*http.Cookie) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, e.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: b}
}

// session reads the confirm session and asserts a 200 that sets no cookie.
func (e *confirmEnv) session(t *testing.T, cookies ...*http.Cookie) wire.ConfirmSession {
	t.Helper()
	r := e.read(t, ConfirmSessionPath, ownerToken, cookies...)
	if r.StatusCode != http.StatusOK || len(r.Header.Values("Set-Cookie")) != 0 {
		t.Fatalf("session = %d %s cookies %v, want 200 and no cookie", r.StatusCode, r.Body, r.Header.Values("Set-Cookie"))
	}
	var out wire.ConfirmSession
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("session body %s: %v", r.Body, err)
	}
	return out
}

func TestConfirmSessionRead(t *testing.T) {
	t.Run("UT-17 no cookie is unlocked false", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		if diff := cmp.Diff(wire.ConfirmSession{}, e.session(t)); diff != "" {
			t.Errorf("session (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-17 a valid cookie is unlocked true with until", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		_, cookie := e.unlock(t, confirmToken)
		until := e.clk.Now().Add(ConfirmSessionTTL).Truncate(time.Second).UTC()
		if diff := cmp.Diff(wire.ConfirmSession{Unlocked: true, Until: &until}, e.session(t, cookie)); diff != "" {
			t.Errorf("session (-want +got):\n%s", diff)
		}
	})
	t.Run("UT-17 a tampered and an expired cookie are unlocked false", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		_, cookie := e.unlock(t, confirmToken)
		tampered := &http.Cookie{Name: ConfirmCookie, Value: cookie.Value + "x"}
		if got := e.session(t, tampered); got.Unlocked || got.Until != nil {
			t.Errorf("tampered = %+v, want locked", got)
		}
		e.clk.Advance(ConfirmSessionTTL)
		if got := e.session(t, cookie); got.Unlocked || got.Until != nil {
			t.Errorf("expired = %+v, want locked", got)
		}
	})
	t.Run("UT-17 the read does not move the expiry", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		_, cookie := e.unlock(t, confirmToken)
		first := e.session(t, cookie)
		e.clk.Advance(time.Hour)
		if diff := cmp.Diff(first, e.session(t, cookie)); diff != "" || !first.Unlocked {
			t.Errorf("session after an hour (-first +got):\n%s", diff)
		}
	})
	t.Run("UT-17 the queue token is 401", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		_, cookie := e.unlock(t, confirmToken)
		if r := e.read(t, ConfirmSessionPath, queueToken, cookie); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("session with the queue token = %d, want 401", r.StatusCode)
		}
	})
	t.Run("UT-17 without a confirm token the route answers 500, never unlocked", func(t *testing.T) {
		e := newConfirmEnv(t, "")
		r := e.read(t, ConfirmSessionPath, ownerToken)
		if r.StatusCode != http.StatusInternalServerError || strings.Contains(string(r.Body), "unlocked\"") {
			t.Errorf("session = %d %s, want 500 without an unlocked field", r.StatusCode, r.Body)
		}
	})
}
