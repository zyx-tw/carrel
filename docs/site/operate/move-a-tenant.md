---
title: Move a tenant to another account
description: Give a person's personal tenant, with its machines, to their new Carrel account after the site changed how people sign in.
type: task
audience: site admins
verified: v0.75.0, 2026-12-17
---

`tenant_transfer` hands a personal tenant to another Carrel account of the same site. Use it when a person
can no longer sign in as the owner of their tenant, such as after the site moved from an outside issuer to
Carrel accounts: their old tenant belongs to the old sign-in, and their new account starts with a new,
empty tenant.

The tenant keeps its name, its addresses, its machines, networks, names, ports, saved keys and quota. Only
its owner changes. Nothing on the machines restarts.

## Before you begin

- The site has no `issuer` in `config.json`, and you are signed in as an admin.
- The person has a Carrel account, active or invited. Make one with `account_create` if not.
- You know the old tenant's name. `tenant_list` lists every tenant.
- The old tenant is active, and none of its operations is still running.
- When the old tenant belongs to a Carrel account of this site, that account is revoked. Carrel refuses
  to move a tenant whose owner can still sign in.

## Steps

1. Ask your agent for a preview:

   > Preview moving the tenant hhh1715 to the account jay.

   The agent calls `tenant_transfer`:

   ```json
   { "tenant": "hhh1715", "account": "jay", "replace_empty": true, "dry_run": true }
   ```

   Use `replace_empty` when the account already has a personal tenant. That tenant must hold nothing.
   Records Carrel keeps about it, such as its storage use and its errors, do not count.

2. Read the answer. Nothing changes yet.

   - `holdings`: what moves, by kind, such as `"machines": 1`.
   - `replaced`: the account's own tenant, which is suspended and kept.
   - `follow_up`: machines whose certificate login still names the old owner.
   - `inherited_keys`: the SSH keys that come with the tenant, by fingerprint. `saved` are the keys
     saved in the tenant, with who saved each one: they go on every new machine. `machines` are the keys
     already on each machine. Check that every key belongs to the person.

3. Run it with the tenant's name in `confirm`:

   ```json
   { "tenant": "hhh1715", "account": "jay", "replace_empty": true, "confirm": "hhh1715" }
   ```

4. When the answer has `follow_up`, the person runs `machine_access_update` on each machine named there,
   with their own username in `grant`. Until then, they log in with their SSH key, not with a lab
   certificate.
5. When the answer has `inherited_keys`, tell the person. They delete a saved key that is not theirs
   with `ssh_key_delete`, and remove a machine key that is not theirs from `~/.ssh/authorized_keys` on
   that machine. The `tenant_transfer_owner` entry in their `audit_list` lists the same keys.

## What happens to the account's own tenant

The account's empty tenant is suspended and kept under the old sign-in. It keeps its name, so that name
is not free for a new tenant. The person's tenant is now the old one, under its old name: the person
passes `tenant` with that name, or leaves it out.

## Verify

1. As the person, ask for `machine_list`. The machines of the old tenant are there.
2. As the person, ask for `whoami`. `default_tenant` is the old tenant's name, and there is 1 tenant.
3. As the person, run `ssh` to a machine. It works as before.
4. Ask for `audit_list` with `"all": true`. It has a `tenant_transfer` entry and a `tenant_transfer_owner`
   entry that names the old and the new owner.

## Roll back

There is no undo. A move to an account that can sign in is final, because Carrel never takes a tenant
from an owner who can still sign in. To give the tenant to a third account, revoke the person's account,
then move it again.

## If it fails

| The message | Cause and fix |
| --- | --- |
| `This site signs people in with its issuer` | The tool is for sites with Carrel accounts only |
| `Tenant not found` | Check the name with `tenant_list` |
| `A project tenant belongs to its group` | Only a personal tenant moves. A project tenant follows its group |
| `The root tenant stays with root` | The root account's tenant never moves |
| `The tenant is suspended` | Run `tenant_resume` first |
| `The tenant's account ... can still sign in` | Run `account_revoke` on that account first |
| `No account has this username` | Make the account with `account_create` |
| `The account is revoked` | Only an active or invited account receives a tenant |
| `The tenant has unfinished operations` | Wait for them. `operation_list` shows them |
| `The account already has its personal tenant` | Add `"replace_empty": true` |
| `The account's tenant ... still holds things` | `holdings` lists them. The person removes them, or keeps that tenant and you do not move |
| `Pass confirm with the tenant's name` | Add `"confirm"` with the tenant's name |

## Related

- [Carrel accounts](carrel-accounts.md)
- [`tenant_transfer`](../reference/tools-admin.md#tenant-transfer)
- [`machine_access_update`](../reference/tools-core.md#machine-access-update)
