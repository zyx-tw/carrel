---
title: Machines for members
description: Give every member of a group the same machine in their own tenant, and shut those machines down or remove them at the end.
type: task
audience: site admins
verified: v0.76.0, 2026-12-18
---

`group_machines_create` makes the same machine for every member of a group, or for each account you list,
in that person's own tenant. `group_machines_power` shuts those machines down, and `group_machines_delete`
removes them at the end of a course or a plan. All 3 work on a site with Carrel accounts. To invite the
people first, see [Invite a list of people](invite-a-list.md).

## What an admin can and cannot do

| An admin can | An admin cannot |
| --- | --- |
| Make a machine in a member's tenant, which counts against the member's quota | Log in to it: it takes the member's saved keys, not the admin's |
| Put their own key on it, with `admin_ssh_keys` | Do that quietly: each audit entry counts the admin's keys |
| Choose the image, size, network and labels | Run anything inside it: the spec takes no `packages`, `runcmd` or `health_checks` |
| Shut down or remove the machines this tool made for a group | Reach a member's other machines through the group |
| Reach a member's own machine by naming the account | Skip the grace period of a delete |
| See each machine's name, state, disks, snapshots and backups in `dry_run` | See what is on the disks |

The machine belongs to the member. They start, change, rename and delete it like any machine of theirs.
Their machine page shows **Made by** with the admin's name and the time. Each machine has 1 audit entry with the admin
as the actor and the whole spec, in the member's tenant, so the member sees it in **Audit log**.

## Before you begin

- The site has no `issuer` in `config.json`, and you are signed in as an admin.
- The people have accounts and tenants. `account_import` makes both. A person invited with
  `account_create` gets a tenant at their first sign-in.
- Each person has saved an SSH key in their tenant: **SSH keys** in the console, or `ssh_key_create`.
- Not the `admins` group, and not a project group: a project group shares 1 tenant, so use `machine_create` there.

## Give each member a machine

1. Open **Groups** in the admin pages, pick the group and choose **Give each member a machine**, or ask your agent:

   > Give every member of the group workshop a small Debian machine named lab.

   The agent calls `group_machines_create`:

   ```json
   { "group": "workshop", "spec": { "name": "lab", "size": "small" } }
   ```

   `spec` takes the arguments of `machine_create` that shape the machine: `name`, `kind`, `image`, `size`, `cpu`,
   `memory_mb`, `disk_gb`, `nested_virt`, `ipv6`, `network_access`, `swap_mb`, `public_ssh`, `site` and `labels`.
   It takes no `packages`, `runcmd` or `health_checks`: nothing runs inside a member's machine on your behalf.
   For course software, put it in an image ([Update the images](update-images.md)) and name that `image`. `accounts` (a list of usernames) replaces `group`; 1 username is the
   single case.

2. Choose **Preview**, or call it with `"dry_run": true`. Each person has an action: `create`, `exists`
   (this tool made that machine already) or `refused` with a code. `total` is what all the machines take,
   and `capacity` is what the site has free. The machines of the call are counted together: once the
   site is full, each person after that is refused with `capacity_exhausted`.

3. Run it. The answer is an admin job. It makes `batch` machines at a time (5 by default, at most 10), each
   one a `machine_create` operation in the person's tenant that the person sees in **Activity**.

4. Follow the job with `operation_get`. Its `progress` lists every person with `succeeded`, `failed`,
   `refused`, `running` or `waiting`.

5. Run the same call again whenever you like. It skips each `exists` and makes only the machines still missing.

`operation_cancel` on the job stops it starting more machines. The ones it started run on.

## A member with no key

A person with no saved key gets no machine yet (`no_ssh_key`). A machine nobody can log in to helps
nobody, and putting a key in later restarts the machine (`machine_access_reset`).

Tell the people to sign in and save a key, then run the same call again. It makes the missing machines.

## Shut the machines down

Call `group_machines_power` with `"action": "shutdown"`, or choose **Shut down their machines**:

```json
{ "group": "workshop", "machine": "lab", "action": "shutdown" }
```

Every disk is kept. The member sees **Stopped by an admin** on the machine page and can start it again.
Nothing is deleted.

## Remove the machines

1. Call `group_machines_delete` with `"dry_run": true`, or choose **Remove their machines** and then
   **Preview**. The answer lists every machine with its owner, disks, snapshots and backups, and the
   `confirm` the call needs, such as `"workshop 78"`.

2. Run it with that `confirm` and, if you like, `grace_days` (7 by default, 1 to 30):

   ```json
   { "group": "workshop", "machine": "lab", "confirm": "workshop 78", "grace_days": 14 }
   ```

3. Each machine shuts down now. It is deleted when `grace_days` have passed.

### During the grace period

- The member still has the machine. **Removal** on its page says who removes it and when it goes.
- The member can start it and copy their data off. The delete still happens.
- The member can delete it themselves sooner.
- The machine still counts against the member's quota.
- You take a removal back with the same call and `"undo": true`. The machine stays, shut down.

When the grace ends, the site's maintenance pass (every 5 minutes) deletes the machine with
`machine_delete` in the member's tenant, with 1 more audit entry. A snapshot the member made meanwhile
holds the delete: the machine stays, and the admin sees `held` in the next `dry_run`.

### What a call reaches

- With `group`: only the machines `group_machines_create` made for that group. A machine with snapshots or
  backups is listed and skipped (`has_snapshots`).
- With `accounts`: each person's machine of that name, made by this tool or not. `made_by: member` marks
  the person's own machines, and the audit entry records it.

## Verify

1. `operation_get` on the job: `"state": "succeeded"`, and every person in `progress`.
2. As a member: `machine_get` shows `created_by` with the admin's name, and SSH works with the member's key.
3. Run the same `group_machines_create` again: every person shows `exists`, and no machine is made.
4. `audit_list` with `"all": true`: 1 `group_machines_create` entry for each machine, with its `spec`.

## Roll back

- Machines made by mistake: remove them with `group_machines_delete`. They go after the grace period.
- A removal made by mistake: run the same `group_machines_delete` with `"undo": true` before the grace ends.
- A shutdown: the member starts the machine with `machine_power`, or you leave it for them.

## If it fails

| The code | Cause and fix |
| --- | --- |
| `no_ssh_key` | The person saved no key. They sign in and save one; run the call again |
| `no_tenant` | The account has no tenant yet. It is made at the first sign-in |
| `no_account`, `account_not_active` | No account has that username, or it is pending or revoked |
| `tenant_suspended` | Resume the tenant with `tenant_resume` |
| `name_taken` | The person has their own machine of that name. Pick another `name` |
| `quota_exceeded` | The person's limits are too small. Raise them with `quota_update` |
| `capacity_exhausted` | The site has no room for more machines. Make them smaller, add a node, or run the call again once room is free |
| `not_made_for_group` | The group never reaches this machine. Name the account to reach it |
| `has_snapshots` | Delete the snapshots first, or name the account |

## Related

- [Invite a list of people](invite-a-list.md)
- [Carrel accounts](carrel-accounts.md)
- [`group_machines_create`](../reference/tools-admin.md#group-machines-create)
- [`group_machines_power`](../reference/tools-admin.md#group-machines-power)
- [`group_machines_delete`](../reference/tools-admin.md#group-machines-delete)
