---
title: Share machines in a group
description: Let every member of a project use the same machines, and log in to them with their own key.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

A project has a tenant of its own, with its own quota. Every member can see, change and delete its
machines. To log in to one, a member also needs their key on it.

## Before you begin

- You are a member of the project. `whoami` lists your tenants, and a project's has
  `"kind": "project"`. An admin adds members: in the site's identity provider, or with
  [`group_create`](../reference/tools-admin.md#group-create) on a site with Carrel accounts.
- The machine is a VM or a container with a Linux that runs systemd.

## Steps

1. Create the machine in the project's tenant:

   > Create a machine called shared in the tenant vision on Carrel.

   Your agent adds `"tenant": "vision"` to every call for it.

2. Log in and install `carrel-keys`. Use your site's address:

   ```sh
   f=$(mktemp) && curl -fsSL https://carrel.example.org/apps/v1/keys/install.sh -o "$f" && sudo sh "$f"; rm -f "$f"
   ```

   It prints `carrel-keys installed` and the number of keys. From then on, everyone whose key is saved
   in the tenant can log in as `user`.

3. Each member saves their own key in the tenant:

   > Save my SSH public key ~/.ssh/id_ed25519.pub in the tenant vision on Carrel.

   The machine looks for new keys every minute.

> [!IMPORTANT]
> Every member can save a key, so every member can get in as `user`, who has `sudo`.

## Verify

Another member asks for the machine and logs in with the command from the answer:

> Show the machine shared in the tenant vision.

## Roll back

To stop one key, delete it. It stops working in about a minute:

> Delete my key from the tenant vision.

Keys in `~/.ssh/authorized_keys` on the machine stay, also the one the machine was made with. Remove
those by hand.

To stop using shared keys on a machine, run the same file with `--remove`:

```sh
f=$(mktemp) && curl -fsSL https://carrel.example.org/apps/v1/keys/install.sh -o "$f" && sudo sh "$f" --remove; rm -f "$f"
```

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `Permission denied (publickey)` | Your key is not in the tenant, or it is less than a minute old | `ssh_key_list` with the tenant shows whose keys are saved |
| The machine is not in `machine_list` | The call was for your own tenant | Name the tenant |

## Related

- [Saved keys, and getting back in](saved-keys.md)
- [`ssh_key_create`](../reference/tools-core.md#ssh-key-create)
