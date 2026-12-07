package api

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

// ErrBadTrustedProxy is returned by New for a trusted proxy without prefixes or user header, or one that trusts
// every address.
var ErrBadTrustedProxy = errors.New("api: bad trusted proxy")

// Sec-Fetch-Site is how a browser marks where a request comes from; a proxy-authenticated command must come from the
// UI's own origin, so another site cannot ride the proxy's login (SCENARIOS PA-3).
const (
	secFetchSite       = "Sec-Fetch-Site"
	secFetchSameOrigin = "same-origin"
)

// TrustedProxy lets an authenticating reverse proxy vouch for command callers: a command from a peer in Prefixes
// with a non-empty UserHeader needs no owner token and acts for that user (SCENARIOS PA-2).
type TrustedProxy struct {
	// Prefixes are the addresses the proxy connects from; the TCP peer is checked, never a forwarded header.
	Prefixes []netip.Prefix
	// UserHeader names the header the proxy sets to the authenticated user.
	UserHeader string
	// SecretHeader and Secret, set together, are a header the proxy adds with a shared secret; when set a command
	// also needs it (SCENARIOS PA-6).
	SecretHeader string
	Secret       string
}

func (tp *TrustedProxy) check() error {
	if len(tp.Prefixes) == 0 {
		return fmt.Errorf("%w: no prefixes; list the proxy's addresses under trusted_proxy.cidrs", ErrBadTrustedProxy)
	}
	for _, p := range tp.Prefixes {
		if !p.IsValid() || p.Bits() == 0 {
			return fmt.Errorf("%w: prefix %q trusts every address or none; name the proxy's own address, such as "+
				"192.0.2.10/32", ErrBadTrustedProxy, p)
		}
	}
	if tp.UserHeader == "" {
		return fmt.Errorf("%w: no user header; set trusted_proxy.user_header, such as Remote-User", ErrBadTrustedProxy)
	}
	if (tp.SecretHeader == "") != (tp.Secret == "") {
		return fmt.Errorf("%w: secret header and secret must be set together; set trusted_proxy.secret_header and "+
			"trusted_proxy.secret_env, or neither", ErrBadTrustedProxy)
	}
	return nil
}

// proxyUser returns the user the trusted proxy vouches for in r, empty when proxy auth is off, the peer is not
// trusted or the header is blank.
func (s *Server) proxyUser(r *http.Request) string {
	tp := s.cfg.TrustedProxy
	if tp == nil {
		return ""
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	addr := peer.Addr().Unmap()
	for _, p := range tp.Prefixes {
		if p.Contains(addr) {
			user := strings.TrimSpace(r.Header.Get(tp.UserHeader))
			if user != "" && !s.proxySecretOK(r, tp) {
				return ""
			}
			return user
		}
	}
	return ""
}

// proxySecretOK reports whether r carries the proxy's shared secret, always true when none is configured. A refusal
// is logged with the header's name, never a value.
func (s *Server) proxySecretOK(r *http.Request, tp *TrustedProxy) bool {
	if tp.SecretHeader == "" {
		return true
	}
	got := r.Header.Get(tp.SecretHeader)
	if subtle.ConstantTimeCompare([]byte(got), []byte(tp.Secret)) == 1 {
		return true
	}
	reason := "wrong"
	if got == "" {
		reason = "missing"
	}
	s.cfg.Logger.Warn("api: trusted proxy secret refused", "header", tp.SecretHeader, "reason", reason, "path", r.URL.Path)
	return false
}

// crossOrigin reports whether a browser marked r as coming from another origin than the UI's.
func crossOrigin(r *http.Request) bool {
	site := r.Header.Get(secFetchSite)
	return site != "" && site != secFetchSameOrigin
}
