package main

import (
	"fmt"
	"net/netip"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// trustedProxy is the config's trusted_proxy block for the API, nil when the block is absent (SCENARIOS PA-1).
func trustedProxy(cfg config.Config) (*api.TrustedProxy, error) {
	if cfg.TrustedProxy == nil {
		return nil, nil
	}
	out := &api.TrustedProxy{UserHeader: cfg.TrustedProxy.UserHeader}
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
