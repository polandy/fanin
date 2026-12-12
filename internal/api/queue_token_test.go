package api

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

const queueToken = "queue-secret"

var pathParam = regexp.MustCompile(`\{[^}]*\}`)

// see SCENARIOS AC-4: every command route times every token; the queue token reaches only AuthQueue routes.
func TestQueueTokenTierPerRoute(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.QueueToken = queueToken })
	checked := 0
	for _, rt := range e.reg.Routes() {
		if !isCommand(rt.Pattern) || (rt.Auth != AuthOwner && rt.Auth != AuthQueue) {
			continue
		}
		method, path, _ := strings.Cut(rt.Pattern, " ")
		path = pathParam.ReplaceAllString(path, "x")
		for _, tc := range []struct {
			name, token string
			refused     bool
		}{
			{"none", "", true},
			{"wrong", "guess", true},
			{"queue", queueToken, rt.Auth != AuthQueue},
			{"owner", ownerToken, false},
		} {
			t.Run(rt.Pattern+" "+tc.name, func(t *testing.T) {
				got := e.do(t, method, path, tc.token, nil).StatusCode
				if tc.refused != (got == http.StatusUnauthorized) {
					t.Errorf("status = %d, refused want %v; a queue token reaches only routes with AuthQueue", got, tc.refused)
				}
			})
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no command route checked")
	}
	if got := routeAuth(e.reg, "POST /api/v1/tasks"); got != AuthQueue {
		t.Errorf("POST /api/v1/tasks Auth = %v, want AuthQueue", got)
	}
}

func routeAuth(r *Registry, pattern string) Auth {
	for _, rt := range r.Routes() {
		if rt.Pattern == pattern {
			return rt.Auth
		}
	}
	return -1
}

// see SCENARIOS AC-5: an unset queue token never matches, not even an empty bearer; the owner token still works.
func TestEmptyQueueTokenNeverAuthenticates(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.QueueToken = "" })
	for _, hdr := range []string{"Bearer ", "Bearer", "Bearer guess"} {
		got := e.do(t, http.MethodPost, "/api/v1/tasks", "", map[string]string{"Authorization": hdr})
		if got.StatusCode != http.StatusUnauthorized {
			t.Errorf("Authorization %q: status = %d, want 401", hdr, got.StatusCode)
		}
	}
	if got := e.do(t, http.MethodPost, "/api/v1/tasks", ownerToken, nil); got.StatusCode == http.StatusUnauthorized {
		t.Errorf("owner token: status = %d, want it accepted", got.StatusCode)
	}
}
