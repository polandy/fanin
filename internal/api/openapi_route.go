package api

import (
	_ "embed"
	"net/http"
)

const contentTypeYAML = "application/yaml"

// openAPISpec is a copy of docs/dev/openapi.yaml; TestOpenAPIServedWithoutTokenAP1 keeps them equal.
//
//go:embed openapi.yaml
var openAPISpec []byte

func init() { RegisterBuiltin(registerOpenAPI) }

func registerOpenAPI(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/openapi.yaml", Handler: func(*Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentTypeYAML)
			_, _ = w.Write(openAPISpec)
		})
	}, Auth: AuthPublic})
}
