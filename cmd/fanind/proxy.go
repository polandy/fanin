package main

import (
	"errors"
	"fmt"
	"net/netip"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// errNoProxySecret is a trusted_proxy.secret_env variable that is empty.
var errNoProxySecret = errors.New("fanind: trusted proxy secret is empty")

// trustedProxy is the config's trusted_proxy block for the API, nil when the block is absent (SCENARIOS PA-1).
func trustedProxy(cfg config.Config, getenv func(string) string) (*api.TrustedProxy, error) {
	if cfg.TrustedProxy == nil {
		return nil, nil
	}
	out := &api.TrustedProxy{UserHeader: cfg.TrustedProxy.UserHeader}
	if cfg.TrustedProxy.SecretEnv != "" {
		out.SecretHeader = cfg.TrustedProxy.SecretHeader
		if out.Secret = getenv(cfg.TrustedProxy.SecretEnv); out.Secret == "" {
			return nil, fmt.Errorf("%w: $%s is empty; export the proxy's shared secret there (trusted_proxy.secret_env in "+
				"fanin.yaml)", errNoProxySecret, cfg.TrustedProxy.SecretEnv)
		}
	}
	for _, c := range cfg.TrustedProxy.Cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxy.cidrs %q: %w; write it as an address with a prefix length, such as "+
				"192.0.2.10/32", c, err)
		}
		out.Prefixes = append(out.Prefixes, p)
	}
	return out, nil
}
