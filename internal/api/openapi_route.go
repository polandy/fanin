package api

import (
	"net/http"

	devdocs "github.com/polandy/fanin/docs/dev"
)

const contentTypeYAML = "application/yaml"

func init() { RegisterBuiltin(registerOpenAPI) }

func registerOpenAPI(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/openapi.yaml", Handler: func(*Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentTypeYAML)
			_, _ = w.Write(devdocs.OpenAPI)
		})
	}, Auth: AuthPublic})
}
