# ADR-0024: The web UI holds the confirm credential as its own session cookie

Status: accepted (owner task fanin-656, 2026-12-15)

## Context

[ADR-0023](0023-two-step-confirmation-with-a-separate-credential.md) splits go and cancel: the owner token asks, the
confirm token approves. The web UI must approve too, but it holds no token ([ui](../spec/ui.md#sign-in-and-commands-scenarios-ui-r06)):
reads and commands use the OIDC session cookie, whose signing key derives from the owner token, so whoever holds the
owner token can mint a session. ADR-0023 therefore refuses a session or proxy user on approve. The confirm token must
never reach a static asset, the snapshot or page storage.

## Decision

- A second, separate session: `POST /api/v1/confirmations/session` (owner tier, so only the signed-in owner from the
  UI's origin) takes the confirm token the owner types once into the UI's "Unlock approvals" dialog. A match sets
  `fanin_confirm`: HttpOnly, SameSite=Strict, `Secure` over HTTPS, path `/api/v1/confirmations`, 8 hours
  (`ConfirmSessionTTL`), its payload (issued, expiry) signed with an HMAC key derived from the confirm token
  (`confirmKey`). A wrong token is 401 and sets nothing.
- Approve and deny accept that cookie when the request carries no bearer and is same-origin (`Sec-Fetch-Site`); a
  bearer decides alone, so the owner token beside a valid cookie stays 401.
- The page keeps the typed token only in the dialog's input until the one POST; it never writes it to a variable that
  outlives the call, `localStorage`, `sessionStorage` or the URL, and JavaScript cannot read the cookie.
- Sign-out drops the cookie; rotating the confirm token ends every confirm session.

## Alternatives

- **The OIDC session approves.** One click, but the owner token can forge it (ADR-0023).
- **The page keeps the token in memory and sends it as a bearer.** Any script in the page could read it; a reload
  asks again.
- **A separate OIDC step-up login.** Strongest, but needs provider support and a second flow; the cookie can move to
  it later without changing the routes.

## Consequences

- An owner-token holder (an agent, a worker) still cannot approve: it would need the confirm token to get the cookie.
- One extra route and cookie; the cookie is stateless like the sign-in cookie, so a copied one works until it expires
  or the confirm token rotates.
- `TestOA79ConfirmSessionCookie` and `TestOA80NoAssetOrSnapshotCarriesTheConfirmToken` hold the properties.
