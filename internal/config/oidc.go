package config

import (
	"net/url"
	"path/filepath"
)

// oidcCallbackPath is the path fanind serves the provider's redirect on.
const oidcCallbackPath = "/auth/callback"

// OIDC is the browser sign-in through an identity provider: the owner signs in at the provider and fanind sets its
// own session cookie. At least one of AllowedSubjects and AllowedEmails names who may sign in (SCENARIOS UI-R06).
type OIDC struct {
	Issuer string `yaml:"issuer"`
	// ClientID is the client registered at the provider.
	ClientID string `yaml:"client_id"`
	// ClientSecretFile is the absolute path of the file holding the client secret; the secret is never in the config.
	ClientSecretFile string `yaml:"client_secret_file"`
	// RedirectURL is the public URL of /auth/callback, as registered at the provider.
	RedirectURL     string   `yaml:"redirect_url"`
	AllowedSubjects []string `yaml:"allowed_subjects"`
	AllowedEmails   []string `yaml:"allowed_emails"`
}

// checkOIDC refuses an issuer that is not https (http only for a loopback host), a relative secret file and a
// redirect_url that is not an absolute URL of /auth/callback.
func (t tree) checkOIDC(o *OIDC) error {
	if o == nil {
		return nil
	}
	path := t.path(fileFanin)
	if u, err := url.Parse(o.Issuer); err != nil || u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackHost(u.Hostname()))) {
		return refErr(path, "/oidc/issuer", o.Issuer, ruleOIDC, "not an https URL",
			"use the provider's https issuer URL (http only for localhost)")
	}
	if !filepath.IsAbs(o.ClientSecretFile) {
		return refErr(path, "/oidc/client_secret_file", o.ClientSecretFile, ruleOIDC, "not an absolute path",
			"write the full path of the file holding the client secret")
	}
	if u, err := url.Parse(o.RedirectURL); err != nil || u.Host == "" || u.Path != oidcCallbackPath {
		return refErr(path, "/oidc/redirect_url", o.RedirectURL, ruleOIDC, "not an absolute URL of "+oidcCallbackPath,
			"use the public address of fanind plus "+oidcCallbackPath+", as registered at the provider")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
