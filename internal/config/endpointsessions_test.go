package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestEndpointSessionsLD38: see SCENARIOS LD-38.
func TestEndpointSessionsLD38(t *testing.T) {
	const hostLine = "      host: local\n"
	for _, tc := range []struct {
		name, line string
		want       int // 0 is a refused config
	}{
		{"unset_is_one", "", 1},
		{"set", "      max_sessions: 3\n", 3},
		{"zero", "      max_sessions: 0\n", 0},
		{"negative", "      max_sessions: -1\n", 0},
		{"no_number", "      max_sessions: many\n", 0},
	} {
		t.Run("LD-38_"+tc.name, func(t *testing.T) {
			entry := replaced(hostLine, hostLine+tc.line)(endpointEntry)
			var raw map[string]any
			if err := yaml.Unmarshal([]byte("kinds:\n"+entry), &raw); err != nil {
				t.Fatal(err)
			}
			if err := validateDoc(schemaWorkerKinds, raw); (err == nil) != (tc.want > 0) {
				t.Fatalf("schema: %v, want ok=%t", err, tc.want > 0)
			}
			if tc.want == 0 {
				return
			}
			cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: endpointKinds(replaced(hostLine, hostLine+tc.line))}))
			if got := cfg.WorkerKinds[endpointKind].Endpoint.Sessions(); got != tc.want {
				t.Errorf("Sessions = %d, want %d", got, tc.want)
			}
		})
	}
	t.Run("LD-38_the_go_check_refuses_a_negative_cap", func(t *testing.T) {
		k := WorkerKind{Endpoint: &Endpoint{BaseURL: endpointURL, Host: HostLocal, MaxSessions: -1}}
		if err := checkEndpoint(fileWorkerKinds, endpointKind, k); err == nil || !strings.Contains(err.Error(), "/endpoint/max_sessions") {
			t.Errorf("check = %v, want it to name /endpoint/max_sessions", err)
		}
	})
}

// TestEndpointServerLD35: see SCENARIOS LD-35.
func TestEndpointServerLD35(t *testing.T) {
	const remote = "https://models.example.com/v"
	for _, tc := range []struct {
		name string
		a, b Endpoint
		same bool
	}{
		{"trailing_slash_and_case", Endpoint{BaseURL: remote}, Endpoint{BaseURL: "https://Models.example.com/v/"}, true},
		{"default_port", Endpoint{BaseURL: remote}, Endpoint{BaseURL: "https://models.example.com:443/v"}, true},
		{"a_remote_server_is_one_from_every_host", Endpoint{BaseURL: remote, Host: "a"}, Endpoint{BaseURL: remote}, true},
		{"loopback_spellings", Endpoint{BaseURL: endpointURL, Host: "a"}, Endpoint{BaseURL: "http://localhost:8080", Host: "a"}, true},
		{"loopback_of_two_hosts", Endpoint{BaseURL: endpointURL, Host: "a"}, Endpoint{BaseURL: endpointURL, Host: "b"}, false},
		{"port", Endpoint{BaseURL: endpointURL, Host: "a"}, Endpoint{BaseURL: "http://127.0.0.1:8081", Host: "a"}, false},
		{"path", Endpoint{BaseURL: remote}, Endpoint{BaseURL: "https://models.example.com/w"}, false},
		{"server", Endpoint{BaseURL: remote}, Endpoint{BaseURL: "https://other.example.com/v"}, false},
		{"unreadable", Endpoint{BaseURL: "http://[", Host: "a"}, Endpoint{BaseURL: "http://[", Host: "b"}, false},
	} {
		t.Run("LD-35_"+tc.name, func(t *testing.T) {
			if a, b := tc.a.Server(), tc.b.Server(); (a == b) != tc.same {
				t.Errorf("servers %q and %q, want same=%t", a, b, tc.same)
			}
		})
	}
}
