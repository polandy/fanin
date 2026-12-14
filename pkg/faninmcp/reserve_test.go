package faninmcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestReserveTool covers SCENARIOS CH-52: fanin_reserve posts to the reserve route and names the number it got.
func TestReserveTool(t *testing.T) {
	args := map[string]any{"series": `migrations/(\d{4})_`}
	t.Run("CH-52_reserves_and_names_the_number", func(t *testing.T) {
		fake := &fakeDaemon{status: http.StatusOK, body: `{"series":"migrations/(\\d{4})_","number":"0080"}`}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolReserve, args)
		if isErr || !strings.Contains(text, "0080") {
			t.Errorf("%s = %q (error %v), want the number 0080", ToolReserve, text, isErr)
		}
		want := []request{{Path: "/api/v1/runs/r2/reserve", Auth: "Bearer " + testToken,
			Body: `{"series":"migrations/(\\d{4})_"}`}}
		if diff := cmp.Diff(want, fake.got); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
	t.Run("CH-52_refusal_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusBadRequest,
			body: `{"error":{"code":"bad_request","message":"project alpha reserves no numbers"}}`})
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolReserve, args)
		if !isErr || !strings.Contains(text, "reserves no numbers") {
			t.Errorf("text = %q (error %v), want the refusal", text, isErr)
		}
	})
	t.Run("CH-52_answer_without_number_is_a_tool_error", func(t *testing.T) {
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{}`})
		t.Cleanup(srv.Close)
		if text, isErr := call(t, connect(t, newClient(t, srv.URL)), ToolReserve, args); !isErr {
			t.Errorf("text = %q, want a tool error", text)
		}
	})
}
