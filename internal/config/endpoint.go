package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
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
	// Host is the only host the kind's runs may start on; KeyFile and ConfigDir are paths there.
	Host string `yaml:"host,omitempty"`
	// MaxSessions caps the runs that live on the endpoint at a time, over all projects; Sessions has the default.
	MaxSessions int `yaml:"max_sessions,omitempty"`
}

// DefaultEndpointSessions is the cap of an endpoint without max_sessions.
const DefaultEndpointSessions = 1

// Sessions is how many runs may live on the endpoint at a time (SCENARIOS LD-38).
func (e Endpoint) Sessions() int {
	if e.MaxSessions < 1 {
		return DefaultEndpointSessions
	}
	return e.MaxSessions
}

// Server names the server behind the endpoint: two kinds that reach the same one give the same name, however they spell
// its URL. A loopback server is one per host (SCENARIOS LD-35).
func (e Endpoint) Server() string {
	u, err := url.Parse(e.BaseURL)
	if err != nil {
		return e.Host + " " + e.BaseURL
	}
	name, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = defaultPorts[u.Scheme]
	}
	path := strings.TrimRight(u.Path, "/")
	if name == "" || isLoopback(name) {
		return e.Host + " " + net.JoinHostPort(loopbackName, port) + path
	}
	return net.JoinHostPort(name, port) + path
}

// defaultPorts are the ports of a base URL that names none.
var defaultPorts = map[string]string{schemeHTTP: "80", schemeHTTPS: "443"}

const (
	ruleEndpoint = "endpoint"
	schemeHTTP   = "http"
	schemeHTTPS  = "https"
	loopbackName = "localhost"
	loopbackV6   = "::1"
	fixBaseURL   = "use https, or http to localhost, 127.x.x.x or [::1], without user info, query or fragment"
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
	// No value is repeated: a key or a password may sit in any of them.
	bad := func(key, what, fix string) error {
		return fmt.Errorf("%w: %s: at %s: %s (rule %s); %s", ErrInvalid, path, pointer("/kinds", name)+key, what,
			ruleEndpoint, fix)
	}
	if name == WorkerKindOpencode {
		return bad("/endpoint", "not a Claude Code kind", "name the endpoint on another kind")
	}
	if len(k.Models) > 0 {
		return bad("/models", "a kind with models and an endpoint", "list the models under endpoint.models only")
	}
	if !validBaseURL(e.BaseURL) {
		return bad("/endpoint/base_url", "no usable endpoint URL", fixBaseURL)
	}
	if e.Host == "" && loopbackURL(e.BaseURL) {
		return bad("/endpoint/host", "missing for a loopback base_url", "name the host that serves the endpoint")
	}
	if e.Host != "" && !hostName.MatchString(e.Host) {
		return bad("/endpoint/host", "not a host name", "name "+HostLocal+" or a host of "+fileHosts)
	}
	if e.MaxSessions < 0 {
		return bad("/endpoint/max_sessions", "below 1", "give the number of runs the server holds at a time")
	}
	if len(e.Models) == 0 {
		return bad("/endpoint/models", "no endpoint models", "map each model alias to the endpoint's model id")
	}
	for alias, id := range e.Models {
		if alias == "" || id == "" {
			return bad("/endpoint/models", "an empty model alias or id", "name both")
		}
	}
	if !filepath.IsAbs(e.ConfigDir) {
		return bad("/endpoint/config_dir", "not an absolute path", "give an absolute path")
	}
	if e.KeyFile != "" && !filepath.IsAbs(e.KeyFile) {
		return bad("/endpoint/key_file", "not an absolute path", "give the path of the file that holds the key")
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

// hostName is the name pattern of settings.schema.json.
var hostName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// loopbackURL reports whether the valid URL raw reaches only the machine it is used on.
func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && isLoopback(u.Hostname())
}

// isLoopback accepts localhost, ::1 and dotted 127.0.0.0/8, as the schema does.
func isLoopback(host string) bool {
	if host == loopbackName || host == loopbackV6 {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && ip.IsLoopback()
}
