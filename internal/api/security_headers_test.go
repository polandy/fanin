package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/version"
)

// see SCENARIOS UI-R01: every web and API answer, errors included, carries the security headers.
func TestUIR01SecurityHeaders(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{uiPath, uiPath + "app.js", "/api/v1/health", "/api/v1/nope", uiPath + "nope.js"} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s X-Content-Type-Options = %q, want nosniff", path, got)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self'", "manifest-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("GET %s Content-Security-Policy = %q, want %q", path, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") {
			t.Errorf("GET %s Content-Security-Policy = %q, must not allow inline code", path, csp)
		}
	}
}

// see SCENARIOS UI-R01: the page ships no inline script or style, so the policy needs no unsafe-inline.
func TestUIR01PageHasNoInlineCode(t *testing.T) {
	e := newEnv(t)
	body := string(e.do(t, http.MethodGet, uiPath, "", nil).Body)
	for _, bad := range []string{"<style", " style=", " onclick=", "javascript:"} {
		if strings.Contains(body, bad) {
			t.Errorf("index.html contains inline code %q", bad)
		}
	}
	for _, line := range strings.Split(body, "<script")[1:] {
		if !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), `type="module"`)), "src=") {
			t.Errorf("inline <script%.30s", line)
		}
	}
}

// see SCENARIOS UI-R01: /health reports the running build id and the page shows it.
func TestUIR01BuildID(t *testing.T) {
	e := newEnv(t)
	body := string(e.do(t, http.MethodGet, "/api/v1/health", "", nil).Body)
	if !strings.Contains(body, `"commit":"`+version.CommitID()+`"`) {
		t.Errorf("health = %s, want commit %q", body, version.CommitID())
	}
	if page := string(e.do(t, http.MethodGet, uiPath, "", nil).Body); !strings.Contains(page, `id="build-id"`) {
		t.Error("index.html has no #build-id element")
	}
}
