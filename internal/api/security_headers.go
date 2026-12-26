package api

import "net/http"

// contentSecurityPolicy lets the page load only its own files: no inline script or style, no framing.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// noSniff is the X-Content-Type-Options value that stops content-type sniffing.
const noSniff = "nosniff"

// securityHeaders sets the content security policy and nosniff on every answer, errors included.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", noSniff)
		next.ServeHTTP(w, r)
	})
}
