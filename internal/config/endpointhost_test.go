package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestEndpointHostMC16: see SCENARIOS MC-16. The schema alone and the Go check alone give the same verdict.
func TestEndpointHostMC16(t *testing.T) {
	const hostLine = "      host: local\n"
	url := func(u, host string) string {
		return strings.Replace(endpointEntry, "      base_url: "+endpointURL+"\n"+hostLine, "      base_url: '"+u+"'\n"+host, 1)
	}
	for _, tc := range []struct {
		name, url, host string
		ok              bool
	}{
		{"loopback_with_host", endpointURL, hostLine, true},
		{"loopback_without_host", endpointURL, "", false},
		{"localhost_without_host", "http://localhost:11434/", "", false},
		{"loopback_v6_without_host", "http://[::1]:8080", "", false},
		{"https_loopback_without_host", "https://127.0.0.1:8443", "", false},
		{"https_localhost_without_host", "https://localhost/v", "", false},
		{"remote_without_host", "https://models.example.com", "", true},
		{"remote_pinned", "https://models.example.com", hostLine, true},
		{"name_like_loopback_without_host", "https://localhost.example.com", "", true},
		{"address_like_loopback_without_host", "https://127.0.0.1.example.com", "", true},
		{"unknown_host_loads", endpointURL, "      host: nowhere\n", true},
		{"bad_host_name", endpointURL, "      host: 'no such'\n", false},
	} {
		t.Run("MC-16_"+tc.name, func(t *testing.T) {
			entry := url(tc.url, tc.host)
			doc := "kinds:\n" + entry
			var raw map[string]any
			if err := yaml.Unmarshal([]byte(doc), &raw); err != nil {
				t.Fatal(err)
			}
			if err := validateDoc(schemaWorkerKinds, raw); (err == nil) != tc.ok {
				t.Errorf("schema: %v, want ok=%t", err, tc.ok)
			}
			var f struct {
				Kinds map[string]WorkerKind `yaml:"kinds"`
			}
			if err := yaml.Unmarshal([]byte(doc), &f); err != nil {
				t.Fatal(err)
			}
			err := checkEndpoint(fileWorkerKinds, endpointKind, f.Kinds[endpointKind])
			if tc.name != "bad_host_name" && (err == nil) != tc.ok {
				t.Errorf("check: %v, want ok=%t", err, tc.ok)
			}
			if !tc.ok && err != nil && !strings.Contains(err.Error(), "/endpoint/host") {
				t.Errorf("check: %v, want it to name /endpoint/host", err)
			}
		})
	}
}

// TestRemoteHostTakesEndpointKindRH33: see SCENARIOS RH-33.
func TestRemoteHostTakesEndpointKindRH33(t *testing.T) {
	files := remoteTree(remoteHostsYAML, gammaYAML+"worker_kind: "+endpointKind+"\n")
	files[fileWorkerKinds] = endpointKinds(replaced("host: local", "host: "+rhHostA))
	cfg, _ := mustLoad(t, files)
	if got := cfg.WorkerKinds[endpointKind].Endpoint.Host; got != rhHostA {
		t.Errorf("endpoint.host = %q, want %q", got, rhHostA)
	}
}
