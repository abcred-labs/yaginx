# OIDC Single Sign-On (SSO)

Yaginx supports multi-provider **OIDC / OAuth 2.0 Single Sign-On** for the management console in both **PostgreSQL Full Mode** (including multi-node clusters) and **SQLite Lite Mode**.

## Supported Login Modes

| Mode | Standard | Best For | `redirect_uri` Required? |
|---|---|---|---|
| **Device Flow (`device`)** | RFC 8628 | LAN/VPN IP addresses, dynamic hosts, non-standard ports, multiple lightweight nodes sharing one Public Client | **No** |
| **Authorization Code + PKCE (`auth_code`)** | OIDC Core + RFC 7636 (`S256`) | Fixed management domain (`publicBaseUrl`) | Yes (`<publicBaseUrl>/api/account/oidc/callback`) |
| **Auto (`auto`, default)** | Automatic | Uses `auth_code` when `publicBaseUrl` is set, otherwise falls back to `device` | Only if `publicBaseUrl` is set |

## Built-in Preset & Custom Providers

By default, Yaginx includes a disabled **Feinian IDS** preset (`id: feinian-ids`, `issuer: https://ids.feinian.net`, `scopes: openid email profile roles`). No client ID, client secret, or email allowlist is pre-filled.

You can enable the built-in preset and also add up to 16 custom OIDC providers (Keycloak, Authentik, Okta, Microsoft Entra ID, Google, etc.) via:
1. **AdminUI**: System → **单点登录** (`/systems/oidc`)
2. **Setup Wizard**: Optional OIDC section in the Administrator step
3. **CLI**: `yaginx sso` (hot-reloads within 5 seconds without restarting the gateway)

## CLI Quick Reference (`yaginx sso`)

```bash
# Inspect current providers (secrets are never printed)
yaginx sso show --config /etc/yaginx/config.json

# Configure and enable the built-in Feinian IDS provider using Device Flow
yaginx sso configure --config /etc/yaginx/config.json \
  --enabled=true \
  --client-id "yaginx-console" \
  --login-mode device \
  --access-policy allowlist \
  --allowed-emails "ops@example.test" \
  --verify

# Add a second custom OIDC provider
yaginx sso configure --config /etc/yaginx/config.json \
  --id keycloak \
  --provider-name "Corp Keycloak" \
  --issuer "https://idp.example.test/realms/ops" \
  --client-id "yaginx-admin" \
  --login-mode device \
  --allowed-roles "gateway-admin" \
  --enabled=true \
  --verify

# Disable or delete a provider
yaginx sso disable --config /etc/yaginx/config.json --id keycloak
yaginx sso delete --config /etc/yaginx/config.json --id keycloak
```

> **Secret Hygiene**: `yaginx sso configure` intentionally does not accept `--client-secret` on the command line. For confidential clients, pass the secret via `--client-secret-stdin`, `--client-secret-prompt`, or the `YAGINX_OIDC_CLIENT_SECRET` environment variable. Public clients (empty secret) are recommended for multi-node Device Flow deployments.

## Security Model

- **Full Console Access**: Every Yaginx account has full gateway administration privileges. Always restrict access via `allowedEmails` / `allowedRoles` (`accessPolicy: allowlist`) or `existing_only`.
- **Verified Email Required**: `email_verified` must be `true` (resolved from `id_token` or `/userinfo` with strict `sub` matching).
- **Break-Glass Local Login**: Local administrator password login remains available even when `hidePasswordLogin` is enabled, so an IdP outage never locks operators out of the gateway.
- **SSRF & Protocol Protection**: OIDC HTTP calls block IMDS/link-local/loopback/redirects at dial time (private RFC1918/ULA IdPs require explicit `allowPrivateNetwork: true`), enforce asymmetric JWS algorithms via JWKS, and validate RFC 9207 `iss` parameters when advertised by the IdP.
