# Signing in

A Context Service behind a gateway that checks OIDC access tokens needs a token from your
identity provider. `contextctl login` gets one with the OAuth 2.0 device flow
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

Other commands now authenticate as you:

```sh
contextctl ctx list
```

Sign out to delete the cached tokens:

```sh
contextctl logout
```

## Configuration

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--issuer` | `CS_OIDC_ISSUER` | none | OIDC issuer URL |
| `--client-id` | `CS_OIDC_CLIENT_ID` | `contextctl` | Public client with the device grant enabled |
| `--scope` | | `openid` | Scopes to request |
| `--no-browser` | | off | Print the URL and code only |

The token and device endpoints come from the issuer's `/.well-known/openid-configuration`.

The client must be a public client with the device authorization grant enabled. If the gateway
checks the token audience, the client must issue tokens for that audience, for example with a
Keycloak audience mapper.

## How tokens are used

- Tokens are cached in `contextctl/token.json` under your user config directory
  (`~/Library/Application Support` on macOS, `$XDG_CONFIG_HOME` or `~/.config` on Linux). The file
  is readable only by you.
- Each request sends the access token as `Authorization: Bearer`. It is also sent as `X-SH-Auth`
  for gateways that read that header.
- An expired access token is refreshed with the cached refresh token. When the refresh token has
  also expired, commands ask you to run `contextctl login` again.
- `CS_TOKEN`, when set, is used instead of the cache. Unset it to use your sign-in.
- `contextctl` never prints tokens.
