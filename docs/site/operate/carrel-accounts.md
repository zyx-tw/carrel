---
title: Carrel accounts
description: Invite people to a site that has no identity provider, replace a lost passkey, and stop an account.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

A site with no `issuer` in `config.json` signs people in itself, with a passkey or a password. An admin
invites each person, and nobody can sign up without an invitation.

## Before you begin

- `issuer` is not in `config.json`. With an issuer, you add people there, and the tools on this page
  answer `unsupported`.
- The account `root` has a password: step 8 of [Minimal install](../install/minimal-install.md#steps).
- You are signed in as an admin, or you have a root shell on the first exit node. There,
  `carrel tool account_create '{"username": "alice"}'` calls the same tool without a sign-in.

## Steps

1. Ask your agent:

   > Invite alice to Carrel.

   It calls `account_create`:

   ```json
   { "username": "alice" }
   ```

   To make an admin, add `"admin": true`. For many people at once, see
   [Invite a list of people](invite-a-list.md).

2. Send `invite_url` from the answer to that person. The link works once, for 48 hours.

3. They open the link, which shows their username, and set a password. The page signs them in and
   the account is then active.

## Verify

Ask for `account_list`. The new account has `"state": "active"`.

## Roll back

> Stop the account alice on Carrel.

Your agent calls `account_revoke`. Sign-in stops, and so do the person's sessions and agents at their next
call. Their machines keep running: `tenant_suspend` stops those.

`account_approve` lets the person in again with the same passkey or password. When `state` in its
answer is `invited`, the account has neither: send a new link, as in step 1.

## Somebody lost their passkey or password

Call `account_create` again with the same username. The new link replaces the passkeys and the password
of that account. They work until the link is used.

## The root account

`root` belongs to the site and is always an admin. No tool changes or stops it. To set a new password,
run this on the first exit node and type the password:

```sh
IFS= read -rs pw && printf '%s\n' "$pw" | pct exec 100 -- /usr/local/bin/carrel \
  -config /etc/carrel/config.json -root-password; unset pw
```

The old password stops working, and every session and agent of `root` has to sign in again.

`carrel tool` on the first exit node and the account `root` share one tenant, `root`. `audit_list` shows
calls from the host as `local:root`.

## If it fails

| The message | Cause and fix |
| --- | --- |
| `root is the site's own account: no tool changes it` | You gave the username `root`. Use the command above |
| `Use at least 12 characters.` | The password is too short |
| `This link has expired or was used.` | Make a new link with `account_create` |
| `This account may not sign in.` | The account is stopped, or its link was never used. `account_list` shows its `state` |

## Related

- [Invite a list of people](invite-a-list.md): many accounts in one call
- [Move a tenant to another account](move-a-tenant.md): a person's old tenant to their new account
- [`account_create`](../reference/tools-admin.md#account-create)
- [`account_revoke`](../reference/tools-admin.md#account-revoke)
- [Identity provider](identity-provider.md)
