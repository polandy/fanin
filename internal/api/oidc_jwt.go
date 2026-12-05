package api

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
)

// ErrBadIDToken marks an id token that failed a check; the sign-in answers 403.
var ErrBadIDToken = errors.New("api: bad id token")

const (
	algRS256 = "RS256"
	algES256 = "ES256"
	// clockSkew is how far past exp an id token still counts.
	clockSkew = 30 * time.Second
)

// keySet is the provider's signing keys by key id.
type keySet struct {
	keys map[string]crypto.PublicKey
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// idClaims are the id token claims fanind checks.
type idClaims struct {
	Iss           string          `json:"iss"`
	Aud           json.RawMessage `json:"aud"`
	Azp           string          `json:"azp"`
	Sub           string          `json:"sub"`
	Email         string          `json:"email"`
	EmailVerified json.RawMessage `json:"email_verified"`
	Nonce         string          `json:"nonce"`
	Exp           json.Number     `json:"exp"`
}

func (c idClaims) verified() bool {
	var b bool
	if json.Unmarshal(c.EmailVerified, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(c.EmailVerified, &s) == nil && s == "true"
}

func (c idClaims) audiences() []string {
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(c.Aud, &many)
	return many
}

// p256Coord is the byte length of a P-256 coordinate.
const p256Coord = 32

func decodeBig(s string) (*big.Int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode key number: %w", err)
	}
	return new(big.Int).SetBytes(raw), nil
}

func (k jwk) public() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err := decodeBig(k.N)
		if err != nil {
			return nil, err
		}
		e, err := decodeBig(k.E)
		if err != nil {
			return nil, err
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	case "EC":
		if k.Crv != "P-256" {
			return nil, fmt.Errorf("curve %q is not P-256", k.Crv)
		}
		x, err := decodeBig(k.X)
		if err != nil {
			return nil, err
		}
		y, err := decodeBig(k.Y)
		if err != nil {
			return nil, err
		}
		point := make([]byte, 1+2*p256Coord)
		point[0] = 4
		if x.BitLen() > 8*p256Coord || y.BitLen() > 8*p256Coord {
			return nil, errors.New("point is not on P-256")
		}
		x.FillBytes(point[1 : 1+p256Coord])
		y.FillBytes(point[1+p256Coord:])
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if err != nil {
			return nil, fmt.Errorf("point is not on P-256: %w", err)
		}
		return pub, nil
	}
	return nil, fmt.Errorf("key type %q is not RSA or EC", k.Kty)
}

// loadKeys fetches the provider's JWKS; a key it cannot use is skipped.
func (c *oidcClient) loadKeys(ctx context.Context, m *providerMeta) (*keySet, error) {
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, m.JWKSURL, &doc); err != nil {
		return nil, err
	}
	ks := &keySet{keys: map[string]crypto.PublicKey{}}
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if pub, err := k.public(); err == nil {
			ks.keys[k.Kid] = pub
		}
	}
	return ks, nil
}

// key returns the key with kid, fetching the set when it is not cached or does not hold kid.
func (c *oidcClient) key(ctx context.Context, m *providerMeta, kid string) (crypto.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keys != nil {
		if k, ok := c.keys.keys[kid]; ok {
			return k, nil
		}
	}
	ks, err := c.loadKeys(ctx, m)
	if err != nil {
		return nil, err
	}
	c.keys = ks
	k, ok := ks.keys[kid]
	if !ok {
		return nil, fmt.Errorf("%w: no signing key %q at %s", ErrBadIDToken, kid, m.JWKSURL)
	}
	return k, nil
}

func badToken(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadIDToken, fmt.Sprintf(format, a...))
}

// verifyIDToken checks the signature and the claims of raw for one sign-in and returns the claims.
func (c *oidcClient) verifyIDToken(ctx context.Context, m *providerMeta, raw, nonce string, now time.Time) (idClaims, error) {
	var claims idClaims
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return claims, badToken("the token is not a JWT")
	}
	var head struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &head); err != nil {
		return claims, badToken("header: %v", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return claims, badToken("signature: %v", err)
	}
	key, err := c.key(ctx, m, head.Kid)
	if err != nil {
		return claims, err
	}
	if err := checkSignature(head.Alg, key, parts[0]+"."+parts[1], sig); err != nil {
		return claims, err
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return claims, badToken("claims: %v", err)
	}
	return claims, c.checkClaims(claims, nonce, now)
}

func decodePart(part string, out any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	return nil
}

func checkSignature(alg string, key crypto.PublicKey, signing string, sig []byte) error {
	sum := sha256.Sum256([]byte(signing))
	switch pub := key.(type) {
	case *rsa.PublicKey:
		if alg == algRS256 && rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil {
			return nil
		}
	case *ecdsa.PublicKey:
		const half = 32
		if alg == algES256 && len(sig) == 2*half &&
			ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:half]), new(big.Int).SetBytes(sig[half:])) {
			return nil
		}
	}
	return badToken("the signature does not verify with algorithm %q", alg)
}

func (c *oidcClient) checkClaims(cl idClaims, nonce string, now time.Time) error {
	if cl.Iss != c.cfg.Issuer {
		return badToken("issuer %q is not %q", cl.Iss, c.cfg.Issuer)
	}
	aud := cl.audiences()
	if !slices.Contains(aud, c.cfg.ClientID) {
		return badToken("audience %v does not name client %q", aud, c.cfg.ClientID)
	}
	if len(aud) > 1 && cl.Azp != c.cfg.ClientID {
		return badToken("authorized party %q is not client %q", cl.Azp, c.cfg.ClientID)
	}
	exp, err := cl.Exp.Int64()
	if err != nil || !now.Before(time.Unix(exp, 0).Add(clockSkew)) {
		return badToken("the token is expired or has no exp")
	}
	if nonce == "" || cl.Nonce != nonce {
		return badToken("the nonce does not match this sign-in")
	}
	if cl.Sub == "" {
		return badToken("the token has no subject")
	}
	return nil
}
