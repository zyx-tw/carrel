---
title: Create a machine
description: Ask for a virtual machine or a container and log in to it over SSH.
type: task
audience: members
verified: v0.69.0, 2026-12-16
---

A machine is a virtual machine (VM) or a container of your own. You have root on it, and it keeps
running after your agent's session ends.

## Before you begin

- [Your agent is connected](connect.md).
- You have an SSH key pair. `ls ~/.ssh/*.pub` shows the public keys you have, and `ssh-keygen -t ed25519`
  makes one.

## Steps

1. Save your public key once, so you never have to give it again. Ask your agent:

   > Save my SSH public key ~/.ssh/id_ed25519.pub on Carrel.

   It calls `ssh_key_create` with the text of the file. Only the public key leaves your computer.

2. Ask for the machine:

   > Create a machine called demo on Carrel.

   It calls `machine_create`:

   ```json
   { "name": "demo" }
   ```

   With no more words than that, you get the default image and size: see
   [Images and sizes](../reference/images-and-sizes.md). To choose, say so: "with Docker and 8 GiB of
   memory" becomes `"image": "debian-13", "memory_mb": 8192`.

3. Wait for the answer. It comes when SSH works, and it has the command to log in.

## Verify

Run the command from the answer, such as `ssh -p 20030 user@carrel.example.org`. Then, in the machine:

```sh
sudo hostname
```

It prints the machine's name, `demo`. In a VM you log in as `user`, who can use `sudo` without a
password. In a container you log in as `root`.

## Delete the machine

Deleting a machine removes its disks and its snapshots, and nothing brings them back.

> Delete the machine demo on Carrel.

Your agent calls `machine_delete`. It has to repeat the name in `confirm`:

```json
{ "machine": "demo", "confirm": "demo" }
```

To keep the disks and stop the machine, ask to shut it down instead.

## Limits

- A name has at most 32 lower-case letters, digits and dashes, and starts with a letter.
- Your quota caps vCPU, memory and disk over all your machines, and a stopped machine still counts.
  Ask for `quota_get` to see what is left.
- A disk can grow later and never shrinks.
- Docker needs a VM. A container does not run it.
- `packages`, `runcmd` and `health_checks` in the request also need a VM. Set a container up over SSH.

## If it fails

| The answer says | Do this |
| --- | --- |
| `Tenant quota would be exceeded` | Pick a smaller size, or delete or freeze a machine you do not need. `request_create` with kind `quota` asks an admin for more |
| `Supply 1 to 20 SSH public keys` | Save a key as in step 1, or pass it in `ssh_keys` |
| `does not match pattern` for `name` | Use lower-case letters, digits and dashes, and start with a letter |
| The operation is still running | Ask for `operation_get` with its id. The work goes on without you |

## Related

- [Open a port](open-a-port.md)
- [Images and sizes](../reference/images-and-sizes.md)
- [`machine_create`](../reference/tools-core.md#machine-create)
