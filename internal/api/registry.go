package api

import (
	"net/http"
	"slices"
	"sync"
)

// Auth is who may call an endpoint.
type Auth int

// The endpoint guards; the zero value is the owner.
const (
	// AuthOwner needs the owner: the owner token, a signed-in session or a trusted proxy user.
	AuthOwner Auth = iota
	// AuthQueue needs the queue token or anything AuthOwner accepts; the queue token opens no other route.
	AuthQueue
	// AuthConfirm needs the confirm token and nothing else: not the owner token, a session or the proxy user.
	AuthConfirm
	// AuthRun needs a bearer token that the handler checks against the run in the path.
	AuthRun
	// AuthWebhook needs no token: the handler checks the delivery's HMAC signature.
	AuthWebhook
	// AuthMetrics needs the metrics token or anything AuthOwner accepts; the metrics token opens no other route.
	AuthMetrics
	// AuthPublic needs nothing: the page's own files, the health check and the sign-in routes. Any route that
	// answers data to the owner uses another value; a GET is guarded by default.
	AuthPublic
)

// Route is one endpoint: a Go 1.22 mux pattern ("GET /api/v1/health") and the handler built for a Server.
// A GET needs the owner unless Auth is AuthPublic; any other method is a command endpoint and needs the token Auth names.
type Route struct {
	Pattern string
	Handler func(*Server) http.Handler
	Auth    Auth
	// StartsWork marks a command that starts work; in drain it answers 503 (SCENARIOS RP-20).
	StartsWork bool
	// MaxBody overrides MaxBodyBytes for this route when it is larger; zero keeps the default.
	MaxBody int64
}

// Registry collects the routes of the API. Each file adds its own, so strands never edit one shared list.
type Registry struct {
	mu     sync.Mutex
	routes []Route
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Add registers route.
func (r *Registry) Add(route Route) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes = append(r.routes, route)
}

// Routes returns the registered routes in registration order.
func (r *Registry) Routes() []Route {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.routes)
}

// Patterns returns the registered patterns, sorted.
func (r *Registry) Patterns() []string {
	var out []string
	for _, rt := range r.Routes() {
		out = append(out, rt.Pattern)
	}
	slices.Sort(out)
	return out
}

var (
	builtinMu sync.Mutex
	builtins  []func(*Registry)
)

// RegisterBuiltin lists fn to run on every registry that RegisterBuiltins fills. A file calls it from init
// with the function that adds its routes.
func RegisterBuiltin(fn func(*Registry)) {
	builtinMu.Lock()
	defer builtinMu.Unlock()
	builtins = append(builtins, fn)
}

// RegisterBuiltins adds the routes of every file that called RegisterBuiltin to r.
func RegisterBuiltins(r *Registry) {
	builtinMu.Lock()
	fns := slices.Clone(builtins)
	builtinMu.Unlock()
	for _, fn := range fns {
		fn(r)
	}
}
