---
title: Use your identity provider
description: Let people sign in with Keycloak or another OpenID Connect provider, and let its groups decide who may.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Carrel has [accounts of its own](carrel-accounts.md). With an OpenID Connect provider, people sign in there
instead, and their groups decide who is a member and who is an admin.

## Before you begin

- A provider that Carrel can reach over https. For one on a private address, see
  [`issuer_addresses`](../reference/site-file.md#the-way-in).
- A group for admins and a group for members.

> [!WARNING]
> Do this before people use the site. A person who signs in with the provider is a new person to Carrel: they get
> a new tenant, and their old machines stay in the old one. `root` and the other Carrel accounts cannot sign in
> while the provider is on.

## Steps

1. In the provider, make a client:

   | Setting | Value |
   | --- | --- |
   | Client ID | `carrel-mcp` |
   | Type | Public, with the authorization code flow and PKCE (`S256`) |
   | Redirect address | `https://carrel.example.org/oauth/callback` |
   | Scopes | `openid`, `profile`, `email` and `offline_access` |
   | Audience in the access token | `carrel-mcp` |
   | Claim `groups` in the access token | The person's groups |

   For Keycloak, this client has all of it. Save it as `keycloak-client.json`, change its two
   addresses, then import it:

   ```json
   {
     "clientId": "carrel-mcp",
     "name": "Carrel MCP",
     "enabled": true,
     "publicClient": true,
     "protocol": "openid-connect",
     "standardFlowEnabled": true,
     "directAccessGrantsEnabled": false,
     "serviceAccountsEnabled": false,
     "redirectUris": ["https://carrel.example.org/oauth/callback"],
     "webOrigins": ["https://carrel.example.org"],
     "attributes": {"pkce.code.challenge.method": "S256"},
     "protocolMappers": [
       {
         "name": "carrel-audience",
         "protocol": "openid-connect",
         "protocolMapper": "oidc-audience-mapper",
         "config": {"included.client.audience": "carrel-mcp", "access.token.claim": "true", "id.token.claim": "false"}
       },
       {
         "name": "carrel-groups",
         "protocol": "openid-connect",
         "protocolMapper": "oidc-group-membership-mapper",
         "config": {"claim.name": "groups", "full.path": "true", "access.token.claim": "true", "id.token.claim": "false", "userinfo.token.claim": "true"}
       }
     ]
   }
   ```

2. Add the provider to [`config.json`](change-the-configuration.md), check the file and restart Carrel:

   ```json
   "issuer": "https://sso.example.org/realms/lab",
   "oidc": {
     "admin_groups": ["carrel-admin"],
     "member_groups": ["carrel-member"]
   }
   ```

   A pattern such as `staff/*` takes every group right under `staff`.

## Verify

Connect an agent and sign in. `whoami` shows your name, and `"admin": true` for a person in `admin_groups`. A person
in none of the groups is refused.

## Share a tenant with a group

```json
"oidc": { "project_group_prefix": "projects/" }
```

Everyone in the group `projects/robots` then shares the tenant `robots`. A person gets it at the next sign-in.

## Stop the machines of people who left

Carrel can ask Keycloak each hour who is still there. When an account is disabled or gone, its tenant is suspended
after 30 days.

1. In Keycloak, make a confidential client with a service account, and give that account the role `view-users` of
   `realm-management`.
2. Write the client's secret to a file that only `carrel` can read, and add the 4 keys to `config.json`:

   ```json
   "keycloak_url": "https://sso.example.org",
   "keycloak_realm": "lab",
   "keycloak_client_id": "carrel-directory",
   "keycloak_client_secret_file": "/etc/carrel/keycloak-secret"
   ```

3. Look at `tenant_list` at once. `grace_reason` and `grace_started_at` show who will be suspended.

> [!WARNING]
> Tenants of Carrel accounts from before the provider count as `disabled`. They are suspended too.

`tenant_resume` brings a tenant back.

## Roll back

Put the old `config.json` back and restart Carrel. The Carrel accounts work again, with their tenants. Tenants that
people got through the provider stay, and nobody can reach them.

## If it fails

| What you see | Do this |
| --- | --- |
| The provider says that the redirect address is wrong | It must be `origin` with `/oauth/callback`, letter for letter |
| `oauth_exchange_refused` with `current lab membership required` in the log | The person is in none of your groups, or the token has no `groups` claim |
| `token_exchange_refused` in the log | The provider refused. Its own log has the reason. Often the person may not have `offline_access` |
| `alumni_check_unknown` in the log | The client lacks `view-users`, or the group of a project is gone |

The log is `pct exec 100 -- journalctl -u carrel`.

## Related

- [Carrel accounts](carrel-accounts.md)
- [SSH access for members](ssh-access.md)
- [config.json reference](../reference/config.md)
