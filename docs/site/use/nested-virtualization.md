---
title: Run virtual machines inside a machine
description: Turn on nested virtualization, so KVM, Mininet, a Kubernetes lab or a whole Carrel test site can run in your machine.
type: task
audience: members
verified: v0.81.0, 2026-12-19
---

A machine normally has a generic CPU type, `x86-64-v3`, with no KVM inside. With `nested_virt` it gets the
node's own CPU, and `/dev/kvm` works in it. Use it for KVM and QEMU, Mininet, a Kubernetes lab with its own
virtual machines, or a CPU feature that `x86-64-v3` lacks.

## Before you begin

- A VM. A container cannot have it.
- Room in your quota for what runs inside. Each virtual machine in your machine takes its memory from your
  machine's memory.

## Steps

1. Ask your agent for a new machine:

   > Create a small VM called kvm with nested virtualization on Carrel.

   It calls `machine_create`:

   ```json
   { "name": "kvm", "size": "small", "nested_virt": true }
   ```

   For a machine you already have, ask:

   > Turn on nested virtualization for demo on Carrel.

   It calls `machine_update` with `"nested_virt": true`. Then go on to step 2.

2. A machine you changed takes the new CPU type at its next start. `resize.cpu_type_effective` in the answer
   says so. Ask:

   > Shut down demo, then start it, on Carrel.

   A reboot inside the machine is not enough. It must stop and start.

## Verify

Log in to the machine and run:

```sh
ls -l /dev/kvm
sudo apt-get install -y cpu-checker && sudo kvm-ok
```

`kvm-ok` prints `KVM acceleration can be used`.

## Roll back

> Turn off nested virtualization for kvm on Carrel, then shut it down and start it.

Your agent calls `machine_update` with `"nested_virt": false`, then `machine_power` with `shutdown` and
`start`. After the start, `/dev/kvm` is gone. Virtual machines inside it no longer start.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `Use a VM for nested virtualization or cloud-init commands` | You asked for a container | Ask for a VM: leave out `"kind": "ct"` |
| `/dev/kvm` is missing after `machine_update` | The machine has not stopped since the change | Shut it down and start it |

## Limits

- There is no setting for single CPU flags. `nested_virt` gives the whole host CPU, or nothing.
- A whole Carrel test site needs 16 GiB of memory at least. The script
  [`scripts/test-site/in-carrel.sh`](https://github.com/zyx-tw/carrel/blob/main/scripts/test-site/in-carrel.sh)
  lists the machine to make and the steps to run in it.

## Related

- [Change a machine](change-a-machine.md)
- [`machine_create`](../reference/tools-core.md#machine-create)
- [`machine_update`](../reference/tools-core.md#machine-update)
