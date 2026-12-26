package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestSettingsCacheTTLSF46: see SCENARIOS SF-46. A project whose worker kind asks for a 1h cache gets the 1h cache
// switch in the run's settings env; a 5m kind and an unknown kind get none. Every run turns the MCP idle limit off (RH-22).
func TestSettingsCacheTTLSF46(t *testing.T) {
	kinds := map[string]config.WorkerKind{"kind1h": {CacheTTL: "1h"}, "kind5m": {CacheTTL: "5m"}, "unset": {}}
	tests := []struct {
		kind string
		want map[string]string
	}{
		{"kind1h", map[string]string{EnvPromptCache1H: "1", EnvMCPIdle: "0"}},
		{"kind5m", map[string]string{EnvMCPIdle: "0"}},
		{"unset", map[string]string{EnvMCPIdle: "0"}},
		{"missing", map[string]string{EnvMCPIdle: "0"}},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			run := model.Run{ID: "d1-run-cache", Token: testToken}
			paths, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Kinds: kinds}.Prepare(t.Context(),
				config.Project{WorkerKind: tt.kind}, run, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Env map[string]string `json:"env"`
			}
			readJSONFile(t, paths.Settings, &got)
			if diff := cmp.Diff(tt.want, got.Env); diff != "" {
				t.Errorf("settings env (-want +got):\n%s", diff)
			}
		})
	}
}
