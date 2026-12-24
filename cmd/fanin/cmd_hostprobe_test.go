package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/pkg/faninmcp"
)

func TestRH28HostProbe(t *testing.T) {
	status := http.StatusOK
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	cases := []struct {
		name, url, tunnel, cause string
		status                   int
	}{
		{"answered_is_ok", srv.URL, hosthealth.TunnelOK, "", http.StatusOK},
		{"another_status_is_down", srv.URL, hosthealth.TunnelDown, "502", http.StatusBadGateway},
		{"no_listener_is_down", gone.URL, hosthealth.TunnelDown, "health route", http.StatusOK},
		{"an_unusable_url_is_down", "http://127.0.0.1:x", hosthealth.TunnelDown, "health request", http.StatusOK},
	}
	for _, c := range cases {
		t.Run("RH-28_"+c.name, func(t *testing.T) {
			status = c.status
			code, out, errOut := runArgsIn(t, "", hosthealth.Command, "--url", c.url)
			if code != cli.ExitOK {
				t.Fatalf("exit %d, stderr %s", code, errOut)
			}
			var a hosthealth.Answer
			if err := json.Unmarshal([]byte(out), &a); err != nil {
				t.Fatalf("answer %q: %v", out, err)
			}
			if a.Version != hosthealth.BuildVersion() || a.Protocol != faninmcp.Protocol || a.Tunnel != c.tunnel || !strings.Contains(a.Error, c.cause) {
				t.Errorf("answer = %+v, want tunnel %s with %q", a, c.tunnel, c.cause)
			}
		})
	}
	if path != healthRoute {
		t.Errorf("path = %q, want %q", path, healthRoute)
	}
	for _, args := range [][]string{{}, {"--url"}, {"--url", srv.URL, "more"}} {
		if code, _, _ := runArgsIn(t, "", append([]string{hosthealth.Command}, args...)...); code != cli.ExitUsage {
			t.Errorf("host-probe %v = exit %d, want the usage error", args, code)
		}
	}
}
