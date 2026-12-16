---
title: Saved keys, and getting back in
description: Keep your SSH public keys on Carrel, and get into a virtual machine again when no key works.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

A saved key goes on every machine you create from then on. Machines you have already do not change,
except those that use [shared keys](share-machines.md).

## Before you begin

- [Your agent is connected](connect.md).
- To get back in: a VM that Carrel set up. A container, or a machine you installed from an ISO, does not
  take new keys this way.

## Save or remove a key

> Save my SSH public key ~/.ssh/id_ed25519.pub on Carrel.

`ssh_key_create` takes the text of the file in `key`. Never send the private key, the file without
`.pub`.

> Show my saved keys on Carrel, and delete the one from my old laptop.

`ssh_key_list` shows each key with an `id`, and `ssh_key_delete` takes it in `ssh_key_id`. The key
stays on the machines that have it already: remove it there from `~/.ssh/authorized_keys`.

When you give a key in the request for a machine, only that machine gets it. Without one, the machine gets your saved keys,
or else the keys that your site [fetches for you](../operate/ssh-access.md#fetch-keys-from-your-portal).

## Get back in when no key works

You lost the private key, or `~/.ssh/authorized_keys` is empty.

> [!IMPORTANT]
> A running machine is shut down and started. Programs that do not start by themselves stay off.

1. Save the new public key, as above.
2. Ask:

   > None of my keys opens demo any more. Reset its access on Carrel.

   Your agent calls `machine_access_reset`:

   ```json
   { "machine": "demo", "confirm": "demo" }
   ```

3. When you are in, remove the keys you do not trust from `~/.ssh/authorized_keys`. The reset adds keys
   and takes none away.

## Verify

Log in with the command that `machine_get` shows. SSH does not warn you: the machine's host key is the
same as before.

## Roll back

Delete the line with the new key from `~/.ssh/authorized_keys` on the machine, and the key from your
saved keys.

## Limits

- A key with `command=` or `from=` in front loses those options when the reset adds the same key.
- A machine holds at most 50 keys.
- A VM that does not shut down is never forced off. The keys then wait for its next start.
- Settings from the machine's creation for the time zone and for passwords in SSH come back.

## Related

- [Share machines in a group](share-machines.md)
- [`machine_access_reset`](../reference/tools-core.md#machine-access-reset)
- [`machine_console_create`](../reference/tools-machines.md#machine-console-create), for a look at the
  screen of a machine that does not start
