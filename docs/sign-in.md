# Signing in

Context Service verifies OIDC access tokens and takes your identity from them (see
[Authentication](authentication.md)), so it needs a token from your identity provider. `contextctl login` gets one with the OAuth 2.0 device flow
([RFC 8628](https://www.rfc-editor.org/rfc/rfc8628)), caches it, and sends it on every request.

## Sign in

Set the issuer your deployment uses, then sign in:

```sh
export CS_URL=https://context-service.example.com
export CS_OIDC_ISSUER=https://idp.example.com/realms/team
contextctl login
```

`contextctl` prints a URL and a code, opens your browser, and waits. Approve the sign-in in the
browser and the command finishes. On a machine without a browser, use `contextctl login
--no-browser` and open the URL on any device.

Other commands now authenticate as you. `contextctl whoami` shows the subject the service
derived from your token:

```sh
contextctl whoami
contextctl ctx list
```

Sign out to revoke the refresh token at the issuer (when it has a revocation endpoint) and delete
the cached tokens:

```sh
contextctl logout
```

## Configuration

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--issuer` | `CS_OIDC_ISSUER` | none | OIDC issuer URL |
| `--client-id` | `CS_OIDC_CLIENT_ID` | `contextctl` | Public client with the device grant enabled |
| `--scope` | `CS_OIDC_SCOPE` | `openid` | Scopes to request |
| `--audience` | `CS_OIDC_AUDIENCE` | none | API audience to request, for providers that need one |
| `--no-browser` | | off | Print the URL and code only |

The token and device endpoints come from the issuer's `/.well-known/openid-configuration`.

The client must be a public client with the device authorization grant enabled. Its access tokens
must carry an audience listed in the service's `CS_OIDC_AUDIENCE`.

Providers differ in how they issue the audience and a refresh token:

- Keycloak returns a refresh token for `openid`. Add the audience with an audience mapper on the
  client.
- Okta and Auth0 return a refresh token only for the `offline_access` scope:
  `--scope "openid offline_access"`. Auth0 also needs `--audience` set to the API identifier to
  return a JWT access token.

## How tokens are used

- Tokens are cached in `contextctl/token.json` under your user config directory
  (`~/Library/Application Support` on macOS, `$XDG_CONFIG_HOME` or `~/.config` on Linux). The file
  is readable only by you.
- Each request sends the access token as `Authorization: Bearer`.
- The sign-in is for the `CS_URL` you signed in with. Requests to any other URL are sent without
  it, so switch services by running `contextctl login` with the new `CS_URL`.
- The token is never sent over plain `http://` except to `localhost` or a loopback address.
- An expired access token is refreshed with the cached refresh token. When the refresh token has
  also expired, commands ask you to run `contextctl login` again.
- `CS_TOKEN`, when set, is used instead of the cache. Unset it to use your sign-in. It is sent as
  `X-SH-Auth`, and also as `Authorization: Bearer` when it is a JWT. A plain gateway token is not
  sent as Bearer, because a gateway that validates Bearer JWTs would reject it.
- `CS_SUBJECT` does not change who you are. The service ignores `X-Context-Subject` except from
  the control plane.
- `contextctl` never prints tokens.
