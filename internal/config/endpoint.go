package config

import (
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
)

// Endpoint is an Anthropic-compatible /v1/messages server a worker kind runs against (SCENARIOS MC-9).
type Endpoint struct {
	// BaseURL is https, or http to a loopback address.
	BaseURL string `yaml:"base_url"`
	// Models maps the model aliases of the kind to the model ids the endpoint knows.
	Models map[string]string `yaml:"models"`
	// KeyFile holds the endpoint's key; empty for a server without one. Loading the config never reads it.
	KeyFile string `yaml:"key_file,omitempty"`
	// ConfigDir is the Claude config directory of the kind's runs.
	ConfigDir string `yaml:"config_dir"`
}

const (
	ruleEndpoint  = "endpoint"
	schemeHTTP    = "http"
	schemeHTTPS   = "https"
	loopbackName  = "localhost"
	loopbackV6    = "::1"
	fixBaseURL    = "use https, or http to localhost, 127.x.x.x or [::1], without user info, query or fragment"
	msgBadBaseURL = "no usable endpoint URL"
)

// baseURLShape is the pattern of base_url in the schema, without its loopback rule.
var baseURLShape = regexp.MustCompile(`^https?://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:` + portPattern + `)?` +
	`(/([^\s?#%]|%[0-9A-Fa-f]{2})*)?$`)

// portPattern matches a port up to 65535.
const portPattern = `(6553[0-5]|655[0-2][0-9]|65[0-4][0-9]{2}|6[0-4][0-9]{3}|[1-5]?[0-9]{1,4})`

// checkEndpoint checks the endpoint block of kind name; the schema states the same rules.
func checkEndpoint(path, name string, k WorkerKind) error {
	e := k.Endpoint
	if e == nil {
		return nil
	}
	at := pointer("/kinds", name, "endpoint")
	if name == WorkerKindOpencode {
		return refErr(path, at, name, ruleEndpoint, "not a Claude Code kind", "name the endpoint on another kind")
	}
	if len(k.Models) > 0 {
		return refErr(path, pointer("/kinds", name, "models"), name, ruleEndpoint,
			"a kind with models and an endpoint", "list the models under endpoint.models only")
	}
	if !validBaseURL(e.BaseURL) {
		// The value is not repeated: a URL may carry a password.
		return fmt.Errorf("%w: %s: at %s/base_url: %s (rule %s); %s", ErrInvalid, path, at, msgBadBaseURL,
			ruleEndpoint, fixBaseURL)
	}
	if len(e.Models) == 0 {
		return refErr(path, at+"/models", name, ruleEndpoint, "a kind with no endpoint models",
			"map each model alias to the endpoint's model id")
	}
	for _, alias := range slices.Sorted(maps.Keys(e.Models)) {
		if alias == "" || e.Models[alias] == "" {
			return refErr(path, pointer(at+"/models", alias), e.Models[alias], ruleEndpoint,
				"an empty model alias or id", "name both")
		}
	}
	if !filepath.IsAbs(e.ConfigDir) {
		return refErr(path, at+"/config_dir", e.ConfigDir, ruleEndpoint, "not an absolute path", "give an absolute path")
	}
	if e.KeyFile != "" && !filepath.IsAbs(e.KeyFile) {
		return refErr(path, at+"/key_file", e.KeyFile, ruleEndpoint, "not an absolute path", "give an absolute path")
	}
	return nil
}

func validBaseURL(raw string) bool {
	if !baseURLShape.MatchString(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case schemeHTTPS:
		return true
	case schemeHTTP:
		return isLoopback(u.Hostname())
	}
	return false
}

// isLoopback accepts localhost, ::1 and dotted 127.0.0.0/8, as the schema does.
func isLoopback(host string) bool {
	if host == loopbackName || host == loopbackV6 {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && ip.IsLoopback()
}
