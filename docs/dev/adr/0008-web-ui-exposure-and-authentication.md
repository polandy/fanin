# 0008 Web UI: exposure and authentication

Status: accepted (owner decision E-M5, 2026-12-02). Scenario: UI-R06.

## Context

Every `GET` of fanind answered anyone who reached `listen`, with every task, question, hold and event detail, and
commands asked for the owner token through `window.prompt`, kept in `sessionStorage`. The web UI review (C1, E1) named
the options for putting the UI on a LAN or behind a proxy:

- **a. Network only.** Keep reads open, bind to loopback or a tailnet. Nothing to build; one stray bind address or
  proxy exposes everything, and the token prompt stays.
- **b. Sign-in in fanind.** Every read and command needs an authenticated owner; the browser signs in once.
- **c. Proxy only.** Leave authentication to a forward-auth proxy and trust its header (already possible, PA-1).
  Works, but fanind alone is then open and the proxy becomes the only guard.

Within b: a pasted token again (b1), a password in fanind (b2), or OIDC (b3).

## Decision

Option b3: OIDC, like the owner's other self-hosted apps. fanind is a confidential client of a configurable issuer
(authorization code with PKCE, state and nonce, client secret read from a file) and allows a configured subject or
verified email. After the callback it sets its own session cookie; the identity provider is not asked again.

- No provider is hard-coded and no dependency is added: discovery, JWKS (RS256, ES256) and the claim checks are
  stdlib code in `internal/api`.
- Sessions are stateless: the cookie is the user and expiry sealed with HMAC-SHA256 under a key derived from the owner
  token. Nothing is stored, so there is no migration and a restart keeps sessions; rotating the owner token ends all
  of them.
- Credential order: a present bearer decides alone (a wrong one is 401, never rescued by a cookie), then the session,
  then the trusted proxy (c stays available). The CLI and scripts keep the bearer.
- A session or proxy command with a cross-site `Sec-Fetch-Site` is refused, as SameSite=Lax alone does not cover
  every browser.
- `whoami` and `health` stay public: the page needs `whoami` to know whether sign-in exists before it has a session.

## Consequences

- Breaking for unauthenticated readers (CHANGELOG); Prometheus needs a bearer token.
- No server-side revocation: sign-out clears the browser's cookie, a copied cookie lives until its 30 days end or the
  owner token is rotated. Accepted for a single-owner tool; a session table is the follow-up if that changes.
- The owner token is now the root of the session key; leaking it is already total.
- The allowed list is config, restart-only; fanind trusts the provider's `email_verified`.
- Local development without a provider uses the bearer token or a fake provider (as the tests do).
