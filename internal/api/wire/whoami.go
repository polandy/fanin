package wire

// WhoAmI is the answer of GET /api/v1/whoami, which needs no credentials so the UI can tell whether to sign in
// (SCENARIOS PA-5, UI-R06).
type WhoAmI struct {
	// ProxyUser is the user a trusted proxy vouches for on this request, empty without one.
	ProxyUser string `json:"proxy_user,omitempty"`
	// User is the authenticated actor: "owner" for the owner token, else the signed-in or proxy user; empty when
	// the request is not authenticated.
	User string `json:"user,omitempty"`
	// OIDC is true when sign-in through an identity provider is configured.
	OIDC bool `json:"oidc,omitempty"`
	// Session is true when the request is signed in by the session cookie, so sign-out applies.
	Session bool `json:"session,omitempty"`
}
