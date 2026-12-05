package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// errOIDCSecret is a client secret file that cannot be read or is empty.
var errOIDCSecret = errors.New("oidc client secret unreadable")

// oidcOf is the config's oidc block for the API with the client secret read from its file, nil when the block is
// absent (SCENARIOS UI-R06).
func oidcOf(cfg config.Config) (*api.OIDC, error) {
	o := cfg.OIDC
	if o == nil {
		return nil, nil
	}
	raw, err := os.ReadFile(o.ClientSecretFile)
	if err != nil {
		return nil, fmt.Errorf("%w: oidc.client_secret_file %q: %w; create the file with the client secret from the provider",
			errOIDCSecret, o.ClientSecretFile, err)
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return nil, fmt.Errorf("%w: oidc.client_secret_file %q is empty; put the client secret from the provider in it",
			errOIDCSecret, o.ClientSecretFile)
	}
	return &api.OIDC{Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: secret, RedirectURL: o.RedirectURL,
		AllowedSubjects: o.AllowedSubjects, AllowedEmails: o.AllowedEmails}, nil
}
