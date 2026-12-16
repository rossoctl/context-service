# Authentication and the trust boundary

Context Service authenticates every caller itself. It does not trust a gateway, a network
location, or a header to say who the caller is. A request that reaches the Service directly, past
any ingress, gets the same checks as one that came through it.

## Callers and routes

| Caller | Routes | Credential | Subject |
|---|---|---|---|
| Users and agents | `/v1/...` | OIDC bearer JWT (or a demo token) | From the verified token |
| Moca (control plane) | `/internal/v1/...`, `POST .../upload-capabilities`, and any `/v1/...` | `Authorization: Bearer $CS_CONTROL_PLANE_TOKEN` | Delegated in `X-Context-Subject` |
| Sandbox uploads | `PUT /v1/uploads/{id}` only | One-time ES256 upload token | None; the token names one upload |
| Anyone | `GET /healthz`, `GET /.well-known/jwks.json` | None | None |

Every other `/v1` route returns `401` with `WWW-Authenticate: Bearer` when the request has no
credential the service accepts. `GET /v1/whoami` returns the subject the service derived, which is
what `contextctl whoami` prints.

`X-Context-Subject` is honored only alongside the control-plane token. From any other caller it is
ignored, so a forged header cannot select another identity. The control plane cannot delegate to
`user:anonymous` or `service:context-service-admin`.

An upload token is accepted only by the `PUT /v1/uploads/{id}` it was issued for. It is not a
credential for any other route, including other uploads.

## OIDC bearer tokens

Configure the service with the issuer and the audience your identity provider puts in access
tokens:

| Variable | Default | Meaning |
|---|---|---|
| `CS_OIDC_ISSUER` | none | Issuer URL, exactly as it appears in the `iss` claim (Auth0 keeps a trailing slash) |
| `CS_OIDC_AUDIENCE` | none | Accepted audiences, comma separated. Required with an issuer |
| `CS_OIDC_JWKS_URL` | discovered | Signing keys URL. Default: `jwks_uri` from the issuer's `/.well-known/openid-configuration` |
| `CS_OIDC_SUBJECT_CLAIM` | `sub` | Claim that names the user, for example `preferred_username` or `email` |

The service checks the signature (RS256 or ES256) against the issuer's keys, and the `iss`, `aud`,
`exp`, and `nbf` claims, with one minute of clock skew. The subject is `user:<claim value>`.
Signing keys are cached and refreshed hourly, or on an unknown key ID at most once a minute.
Issuer and key URLs must use HTTPS, except on loopback addresses.

Pick the subject claim before users create contexts. Grants name subjects, so changing the claim
later changes who owns what.

`contextctl login` gets a token from the same issuer with the device flow; see
[Signing in](sign-in.md). The access token must carry the audience in `CS_OIDC_AUDIENCE`.

## Demo tokens

`CS_DEMO_TOKENS` maps static bearer tokens to subjects, as `kind:name=token` entries separated by
commas or newlines. Tokens must be at least 16 characters. The service also accepts a demo token
in `X-SH-Auth`, which is where `contextctl` sends a non-JWT `CS_TOKEN`.

Demo tokens never expire and cannot be revoked short of a restart. Use them only for local
clusters. The [Kind quickstart](getting-started.md) generates them for `user:demo`, `user:owner`,
`agent:reader`, `agent:writer`, and `agent:outsider`:

```sh
eval "$(hack/kind-quickstart.sh env)"              # user:demo
eval "$(hack/kind-quickstart.sh env agent:reader)" # another subject
contextctl whoami
```

With neither OIDC nor demo tokens configured, only the control plane can call `/v1`. The service
logs which modes are enabled at startup.

## Deployment requirements

- Keep the Service `ClusterIP`. The Kind quickstart patches it to a `NodePort` labeled
  `context.rossoctl.io/demo-only`; do not copy that to a shared cluster.
- Expose the API through an ingress or gateway with TLS. The gateway may also check tokens, but the
  service does not depend on it.
- Keep `CS_CONTROL_PLANE_TOKEN` in a Secret readable only by Context Service and Moca.
- Add a NetworkPolicy so Sandbox Pods can reach Context Service only for uploads, or not at all.
  The control-plane token is the boundary for trusted routes; the policy limits what a leaked
  token or a compromised Sandbox can reach.

## Upgrading from header-based identity

Before this change the service trusted `X-Context-Subject` from any caller and fell back to
`user:anonymous`. After upgrading:

- Contexts created without a subject are owned by `user:anonymous`, which no caller can be any
  more. To keep one, add a real subject to the PVC's `context.rossoctl.io/access-grants`
  annotation with `kubectl`, or recreate the context.
- `CS_SUBJECT` no longer switches identity in `contextctl`; sign in as the user instead.
- A gateway that injected `X-Context-Subject` must instead pass the bearer token through.
