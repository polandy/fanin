package main

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

const (
	userHeader = "Remote-User"
	proxyCIDR  = "192.0.2.10/32"
	secretVar  = "PROXY_SECRET"
	secretHdr  = "X-Proxy-Secret"
)

func noEnv(string) string { return "" }

func TestTrustedProxy(t *testing.T) {
	t.Run("PA-1_no_block_leaves_proxy_auth_off", func(t *testing.T) {
		got, err := trustedProxy(config.Config{}, noEnv)
		if err != nil || got != nil {
			t.Errorf("trustedProxy = %+v, %v; want nil, nil", got, err)
		}
	})
	t.Run("PA-2_the_config_block_reaches_the_api", func(t *testing.T) {
		got, err := trustedProxy(config.Config{TrustedProxy: &config.TrustedProxy{
			Cidrs: []string{proxyCIDR, "2001:db8::/64"}, UserHeader: userHeader}}, noEnv)
		if err != nil {
			t.Fatalf("trustedProxy: %v", err)
		}
		want := &api.TrustedProxy{Prefixes: []netip.Prefix{netip.MustParsePrefix(proxyCIDR),
			netip.MustParsePrefix("2001:db8::/64")}, UserHeader: userHeader}
		if diff := cmp.Diff(want, got, cmp.Comparer(func(a, b netip.Prefix) bool { return a == b })); diff != "" {
			t.Errorf("trustedProxy (-want +got):\n%s", diff)
		}
	})
	t.Run("PA-1_a_bad_cidr_is_an_error", func(t *testing.T) {
		if _, err := trustedProxy(config.Config{TrustedProxy: &config.TrustedProxy{Cidrs: []string{"192.0.2.10"},
			UserHeader: userHeader}}, noEnv); err == nil {
			t.Error("trustedProxy accepted 192.0.2.10 without a prefix length")
		}
	})
	t.Run("PA-6_the_secret_is_read_from_its_variable", func(t *testing.T) {
		cfg := config.Config{TrustedProxy: &config.TrustedProxy{Cidrs: []string{proxyCIDR}, UserHeader: userHeader,
			SecretHeader: secretHdr, SecretEnv: secretVar}}
		got, err := trustedProxy(cfg, func(k string) string { return map[string]string{secretVar: "hush"}[k] })
		if err != nil {
			t.Fatalf("trustedProxy: %v", err)
		}
		if got.SecretHeader != secretHdr || got.Secret != "hush" {
			t.Errorf("secret = %q/%q, want %s/hush", got.SecretHeader, got.Secret, secretHdr)
		}
	})
	t.Run("PA-6_an_empty_secret_variable_is_an_error", func(t *testing.T) {
		cfg := config.Config{TrustedProxy: &config.TrustedProxy{Cidrs: []string{proxyCIDR}, UserHeader: userHeader,
			SecretHeader: secretHdr, SecretEnv: secretVar}}
		_, err := trustedProxy(cfg, noEnv)
		if !errors.Is(err, errNoProxySecret) || !strings.Contains(err.Error(), secretVar) {
			t.Errorf("trustedProxy = %v, want errNoProxySecret naming PROXY_SECRET", err)
		}
	})
}
