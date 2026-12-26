package ownermcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
)

// see SCENARIOS UT-6
func TestUT6GoAndCancelSendOriginMCPAndNeverApprovesNow(t *testing.T) {
	for _, tool := range []string{ToolGo, ToolCancel} {
		t.Run(tool, func(t *testing.T) {
			var got map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				if err := json.Unmarshal(raw, &got); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"id":"cf-1","action":"go","task":"a1","expires_at":"2026-12-15T10:00:00Z"}`))
			}))
			t.Cleanup(srv.Close)
			cs := connect(t, client.New(srv.URL, "tok", nil), srv.URL)
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool,
				Arguments: map[string]any{argTask: "a1", argConfirm: true}})
			if err != nil || res.IsError {
				t.Fatalf("CallTool = %v %q", err, resultText(res))
			}
			if got["origin"] != "mcp" {
				t.Errorf("body %v, want origin mcp", got)
			}
			if _, ok := got["approves_now"]; ok {
				t.Errorf("body %v carries approves_now; an MCP tool never approves", got)
			}
			if d := cmp.Diff("mcp", got["origin"]); d != "" {
				t.Errorf("origin (-want +got):\n%s", d)
			}
		})
	}
}
