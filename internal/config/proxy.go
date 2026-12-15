package config

import (
	"fmt"
	"net/netip"
)

// TrustedProxy is the authenticating reverse proxy in front of the API: a command from a peer in Cidrs with a
// non-empty UserHeader needs no owner token (SCENARIOS PA-1, PA-2).
type TrustedProxy struct {
	Cidrs      []string `yaml:"cidrs"`
	UserHeader string   `yaml:"user_header"`
	// SecretHeader and SecretEnv, set together, add a fixed header the proxy sends with the secret held in $SecretEnv
	// (SCENARIOS PA-6).
	SecretHeader string `yaml:"secret_header,omitempty"`
	SecretEnv    string `yaml:"secret_env,omitempty"`
}

// checkTrustedProxy refuses a cidr that does not parse and one with prefix length 0, which trusts every peer.
func (t tree) checkTrustedProxy(tp *TrustedProxy) error {
	if tp == nil {
		return nil
	}
	for i, c := range tp.Cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return refErr(t.path(fileFanin), pointer("/trusted_proxy/cidrs", fmt.Sprint(i)), c, ruleProxyCIDR,
				"not a CIDR", "write the proxy's address with its prefix length, such as 192.0.2.10/32")
		}
		if p.Bits() == 0 {
			return refErr(t.path(fileFanin), pointer("/trusted_proxy/cidrs", fmt.Sprint(i)), c, ruleProxyCIDR,
				"every address", "name only the proxy's own address, such as 192.0.2.10/32")
		}
	}
	return nil
}

// checkConfirmToken refuses an owner_confirm_token_env that names the variable of the owner or the queue token: one
// credential could then both ask for and approve a go or cancel.
func (t tree) checkConfirmToken(c Config) error {
	if c.OwnerConfirmTokenEnv == "" {
		return nil
	}
	for _, other := range []string{c.OwnerTokenEnv, c.QueueTokenEnv} {
		if other == c.OwnerConfirmTokenEnv {
			return refErr(t.path(fileFanin), "/owner_confirm_token_env", c.OwnerConfirmTokenEnv, ruleConfirmToken,
				"the variable of the owner or queue token", "name a variable of its own, such as FANIN_CONFIRM_TOKEN")
		}
	}
	return nil
}
