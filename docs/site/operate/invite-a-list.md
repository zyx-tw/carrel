---
title: Invite a list of people
description: Make Carrel accounts for a class or an outside organization in one call, with a group and the same quota for each person.
type: task
audience: site admins
verified: v0.75.0, 2026-12-17
---

`account_import` makes up to 100 accounts in one call on a site with Carrel accounts. Each person gets an
invite link and a personal tenant with the limits you give. To give each person a machine, see [Machines for members](machines-for-members.md). To invite one person, see
[Carrel accounts](carrel-accounts.md).

## Before you begin

- The site has no `issuer` in `config.json`, and you are signed in as an admin.
- You have the list: a username for each person, with a name and an email when you know them.
- A username also names the person's tenant. It starts with a letter and has at most 32 characters.
- For a group, make it first with `group_create`. A batch never joins `admins`.

## Steps

1. Open **Accounts** in the admin pages and choose **Invite a list**, or ask your agent:

   > Invite the people in staff.csv to Carrel, in the group workshop, with 4 vCPU and 8 GiB memory each.

   The agent calls `account_import`:

   ```json
   {
     "accounts": [
       { "username": "chen", "name": "Chen Mei", "email": "chen@example.com" },
       { "username": "lin", "name": "Lin Wei" }
     ],
     "group": "workshop",
     "quota": { "vcpu": 4, "memory_mb": 8192 }
   }
   ```

   On the page, paste one line for each person (`username,name,email`) or pick a CSV file. A first line
   that names the columns is read as a header.

2. Choose **Preview**, or call it with `"dry_run": true`. The answer lists each row's action and every
   row with a problem. Nothing changes.

3. Fix the rows in `problems`, then run it. The whole list is created, or nothing is.

4. Hand each person their `invite_url`. On the page, **Download as CSV** saves the list with the links.
   Carrel sends no mail.

5. Each person opens their link, sees their username and sets a password. The page signs them in.

## How long a link lives

A link from a batch works once, for 7 days. `link_days` sets 1 to 30 days. The links are in the answer
only: not in the audit and not in the log, so save the CSV before you close the page.

## Who has not signed in

`account_list` shows `"state": "invited"` and `invite_expires_at` for each person who has not used their
link. An invited account with no `invite_expires_at` has a link that ended.

To give those people new links, run the same list again with `"renew": true`:

- A person who has not signed in gets a new link, and their old link stops.
- A person who signed in already is skipped.
- A new username in the list is created.

## Verify

1. Ask for `account_list`. Each person is there, with `"state": "invited"`.
2. Ask for `tenant_list`. Each person has a tenant with the limits you gave.
3. Ask for `audit_list`. Each account has one `account_create` entry.

## Roll back

`account_revoke` with a username stops that person's link. `tenant_suspend` stops their tenant.

## If it fails

| The code in `problems` | Cause and fix |
| --- | --- |
| `taken` | An account has that username. A rerun of the same list ends here and changes nothing: use `renew` for new links |
| `duplicate` | The username is on 2 rows. Remove one |
| `invalid_username` | Use lower-case letters, digits, dots, dashes or underscores |
| `bad_slug` | The username makes no tenant name. Start it with a letter and keep it to 32 characters |
| `duplicate_slug` | 2 usernames make the same tenant name, such as `a.b` and `a-b`. Change one |
| `slug_taken` | A tenant or a DNS name has that name. Pick another username |
| `invalid_email`, `invalid_name` | Give one email address, and a name of at most 128 characters |

| The message | Cause and fix |
| --- | --- |
| `A batch has 1 to 100 rows` | Split the list into calls of up to 100 |
| `The site has room for N more tenants` | Tenant numbers end at 254 and are never used again. Invite fewer people |
| `A batch does not join admins` | Make admins one at a time with `group_update` |

## Related

- [Carrel accounts](carrel-accounts.md)
- [`account_import`](../reference/tools-admin.md#account-import)
- [`account_list`](../reference/tools-admin.md#account-list)
