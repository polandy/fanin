package api

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
)

// uiPath is where the embedded web UI is served.
const uiPath = "/ui/"

// webFS holds the static web UI (docs/dev/spec/ui.md); it has no build step and no Go files.
//
//go:embed web
var webFS embed.FS

// manifestType is the media type of the web app manifest, which the system tables may lack.
const manifestType = "application/manifest+json"

func init() {
	if err := mime.AddExtensionType(".webmanifest", manifestType); err != nil {
		panic("api: register the manifest media type: " + err.Error())
	}
	RegisterBuiltin(registerWeb)
}

func registerWeb(r *Registry) {
	files, err := fs.Sub(webFS, "web")
	if err != nil {
		panic("api: embedded web tree is missing: " + err.Error())
	}
	r.Add(Route{Pattern: "GET /{$}", Handler: func(*Server) http.Handler {
		return http.RedirectHandler(uiPath, http.StatusFound)
	}, Auth: AuthPublic})
	r.Add(Route{Pattern: "GET /favicon.ico", Handler: func(*Server) http.Handler {
		return http.RedirectHandler(uiPath+"favicon.ico", http.StatusFound)
	}, Auth: AuthPublic})
	r.Add(Route{Pattern: "GET " + uiPath, Handler: func(*Server) http.Handler {
		return buildETag(http.StripPrefix(uiPath, http.FileServerFS(files)), files)
	}, Auth: AuthPublic})
}
