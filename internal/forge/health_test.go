package forge_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

const statusURL = "https://status.example/api/v2/components.json"

// fakeStatusPage answers every request with code and body, or fails it with err, and records the URLs.
type fakeStatusPage struct {
	code int
	body string
	err  error
	urls []string
}

func (f *fakeStatusPage) RoundTrip(req *http.Request) (*http.Response, error) {
	f.urls = append(f.urls, req.URL.String())
	if f.err != nil {
		return nil, f.err
	}
	return &http.Response{StatusCode: f.code, Body: io.NopCloser(strings.NewReader(f.body)), Request: req}, nil
}

func components(actions string) string {
	return `{"components":[{"name":"Git Operations","status":"operational"},{"name":"Actions","status":"` +
		actions + `"}]}`
}

// see SCENARIOS GH-56
func TestReadHealth(t *testing.T) {
	for _, tc := range []struct {
		name string
		page fakeStatusPage
		want forge.Health
		err  error
	}{
		{name: "GH-56_unreachable_status_page_is_an_error", page: fakeStatusPage{err: errors.New("dial refused")},
			err: forge.ErrNetwork},
		{name: "GH-56_a_status_page_error_code_is_an_error", page: fakeStatusPage{code: 503, body: "down"},
			err: forge.ErrUnreadable},
		{name: "GH-56_an_unparsable_answer_is_an_error", page: fakeStatusPage{code: 200, body: "<html>"},
			err: forge.ErrUnreadable},
		{name: "GH-56_a_missing_component_is_an_error", page: fakeStatusPage{code: 200, body: `{"components":[]}`},
			err: forge.ErrUnreadable},
		{name: "GH-56_a_degraded_component_is_not_operational",
			page: fakeStatusPage{code: 200, body: components("major_outage")},
			want: forge.Health{Text: "Actions: major_outage"}},
		{name: "GH-56_an_operational_component_is_operational",
			page: fakeStatusPage{code: 200, body: components("operational")},
			want: forge.Health{Operational: true, Text: "Actions: operational"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := tc.page
			r := forge.HealthReader{Client: &http.Client{Transport: &page}}
			got, err := r.Read(t.Context(), statusURL, "Actions")
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("Read err = %v, want %v", err, tc.err)
				}
				return
			}
			if diff := cmp.Diff(tc.want, got); err != nil || diff != "" {
				t.Fatalf("Read (-want +got):\n%s err %v", diff, err)
			}
			if diff := cmp.Diff([]string{statusURL}, page.urls); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}
