package main

import (
	"net/netip"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

const userHeader = "Remote-User"

func TestTrustedProxy(t *testing.T) {
	t.Run("PA-1_no_block_leaves_proxy_auth_off", func(t *testing.T) {
		got, err := trustedProxy(config.Config{})
		if err != nil || got != nil {
			t.Errorf("trustedProxy = %+v, %v; want nil, nil", got, err)
		}
	})
	t.Run("PA-2_the_config_block_reaches_the_api", func(t *testing.T) {
		got, err := trustedProxy(config.Config{TrustedProxy: &config.TrustedProxy{
			Cidrs: []string{"192.0.2.10/32", "2001:db8::/64"}, UserHeader: userHeader}})
		if err != nil {
			t.Fatalf("trustedProxy: %v", err)
		}
		want := &api.TrustedProxy{Prefixes: []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32"),
			netip.MustParsePrefix("2001:db8::/64")}, UserHeader: userHeader}
		if diff := cmp.Diff(want, got, cmp.Comparer(func(a, b netip.Prefix) bool { return a == b })); diff != "" {
			t.Errorf("trustedProxy (-want +got):\n%s", diff)
		}
	})
	t.Run("PA-1_a_bad_cidr_is_an_error", func(t *testing.T) {
		if _, err := trustedProxy(config.Config{TrustedProxy: &config.TrustedProxy{Cidrs: []string{"192.0.2.10"},
			UserHeader: userHeader}}); err == nil {
			t.Error("trustedProxy accepted 192.0.2.10 without a prefix length")
		}
	})
}
