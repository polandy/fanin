package config

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const proxyPtr = "/trusted_proxy"

func TestTrustedProxy(t *testing.T) {
	t.Run("PA-1_off_without_the_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.TrustedProxy != nil {
			t.Errorf("TrustedProxy = %+v, want nil", cfg.TrustedProxy)
		}
	})
	t.Run("PA-1_block_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML +
			"trusted_proxy:\n  cidrs: [192.0.2.10/32, \"2001:db8::/64\"]\n  user_header: Remote-User\n"}))
		want := &TrustedProxy{Cidrs: []string{"192.0.2.10/32", "2001:db8::/64"}, UserHeader: "Remote-User"}
		if diff := cmp.Diff(want, cfg.TrustedProxy); diff != "" {
			t.Errorf("TrustedProxy (-want +got):\n%s", diff)
		}
	})
	t.Run("PA-6_secret_pair_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "trusted_proxy:\n  cidrs: [192.0.2.10/32]\n" +
			"  user_header: Remote-User\n  secret_header: X-Proxy-Secret\n  secret_env: FANIN_PROXY_SECRET\n"}))
		want := &TrustedProxy{Cidrs: []string{"192.0.2.10/32"}, UserHeader: "Remote-User",
			SecretHeader: "X-Proxy-Secret", SecretEnv: "FANIN_PROXY_SECRET"}
		if diff := cmp.Diff(want, cfg.TrustedProxy); diff != "" {
			t.Errorf("TrustedProxy (-want +got):\n%s", diff)
		}
		if got := cfg.SecretEnvNames(); !slices.Contains(got, "FANIN_PROXY_SECRET") {
			t.Errorf("SecretEnvNames = %q lacks FANIN_PROXY_SECRET; child processes would inherit it", got)
		}
	})
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"PA-1_empty_cidr_list", "  cidrs: []\n  user_header: Remote-User\n", []string{"/trusted_proxy/cidrs"}},
		{"PA-1_missing_cidrs", "  user_header: Remote-User\n", []string{proxyPtr, "cidrs"}},
		{"PA-1_missing_user_header", "  cidrs: [192.0.2.10/32]\n", []string{proxyPtr, "user_header"}},
		{"PA-1_bad_user_header", "  cidrs: [192.0.2.10/32]\n  user_header: \"Remote User\"\n",
			[]string{"/trusted_proxy/user_header"}},
		{"PA-1_unknown_key", "  cidrs: [192.0.2.10/32]\n  user_header: Remote-User\n  trust_xff: true\n",
			[]string{proxyPtr, "trust_xff"}},
		{"PA-1_ipv4_any_is_refused", "  cidrs: [192.0.2.10/32, 0.0.0.0/0]\n  user_header: Remote-User\n",
			[]string{"/trusted_proxy/cidrs/1", "0.0.0.0/0", ruleProxyCIDR}},
		{"PA-1_ipv6_any_is_refused", "  cidrs: [\"::/0\"]\n  user_header: Remote-User\n",
			[]string{"/trusted_proxy/cidrs/0", "::/0", ruleProxyCIDR}},
		{"PA-6_secret_header_without_env", "  cidrs: [192.0.2.10/32]\n  user_header: Remote-User\n  secret_header: X-Proxy-Secret\n",
			[]string{"/trusted_proxy/secret_env"}},
		{"PA-6_secret_env_without_header", "  cidrs: [192.0.2.10/32]\n  user_header: Remote-User\n  secret_env: FANIN_PROXY_SECRET\n",
			[]string{"/trusted_proxy/secret_header"}},
		{"PA-6_bad_secret_header", "  cidrs: [192.0.2.10/32]\n  user_header: Remote-User\n  secret_header: \"X Secret\"\n  secret_env: A\n",
			[]string{"/trusted_proxy/secret_header"}},
		{"PA-1_not_a_cidr", "  cidrs: [192.0.2.10]\n  user_header: Remote-User\n",
			[]string{"/trusted_proxy/cidrs/0", "192.0.2.10", ruleProxyCIDR}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "trusted_proxy:\n" + tc.body})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range append([]string{fileFanin}, tc.want...) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}
