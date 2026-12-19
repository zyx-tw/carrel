---
title: Change, freeze and delete a machine
description: Give a machine more CPU, memory or disk, rename it, put it away for a while, or delete it.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

A machine keeps its address, its ports and its names through every change on this page. Only deleting
it gives them up.

## Before you begin

- [A machine](create-a-machine.md) of your own. The examples call it `demo`.
- Room in your quota for what you add. `quota_get` shows what is left.

## Steps

1. Ask for the new size:

   > Give demo 2 vCPU, 4 GiB of memory and a 20 GiB disk on Carrel.

   Your agent calls `machine_update`. Name only what changes:

   ```json
   { "machine": "demo", "cpu": 2, "memory_mb": 4096, "disk_gb": 20 }
   ```

2. Restart the machine when its work allows it. It sees the new size after that:

   > Shut demo down on Carrel, then start it.

   It calls `machine_power` with `shutdown`, then with `start`.

To give it less CPU or memory, shut it down first. A disk only grows.

## Verify

Log in and look at the size from inside:

```sh
nproc; free -h; df -h /
```

## Rename a machine

> Rename demo to web on Carrel.

`machine_rename` takes the old name in `confirm`. The name in `<name>.<tenant>.internal` and your SSH
alias change with it. `owner_actions` in the answer has the command that changes the name inside the
machine.

## Freeze a machine you do not need now

A stopped machine still counts in your quota. A frozen one does not: Carrel backs it up, then removes
it from the host. Only its disk size counts, in `frozen_gb`.

1. Delete its [snapshots and its backup schedule](snapshots-and-backups.md). Give back any fixed
   public port, public IP address or special domain it holds.
2. Shut it down.
3. Ask:

   > Freeze demo on Carrel.

   It calls `machine_freeze` with the name again in `confirm`.

To use it again, ask to thaw it, then to start it. `machine_thaw` brings back the same disks and the
same address, and leaves the machine stopped. It needs free quota, as a new machine does.

> [!WARNING]
> The backup is the only copy of a frozen machine. Keep another copy of data you cannot lose.

## Delete a machine

> [!WARNING]
> This removes the disks, the snapshots and the ports. For a frozen machine it removes the backup.
> Nothing brings them back.

> Delete the machine demo on Carrel.

`machine_delete` takes the name again in `confirm`.

## If it fails

| The answer says | Do this |
| --- | --- |
| `Stop the machine before reducing CPU or RAM` | Shut it down, then ask again |
| `Virtual disks cannot shrink` | Make a new machine with a smaller disk and copy your files |
| `Tenant quota would be exceeded` | `dimension` names what is short. Free some, or `request_create` with kind `quota` asks an admin for more |
| `Delete the machine's schedules before growing its disk` | Turn its backups off, change the disk, then turn them on again |
| `Shut the machine down with machine_power before freezing it` | Shut it down, then freeze it |
| `Delete the machine's disk snapshots first` | Delete them: a freeze does not keep snapshots |
| `The machine is frozen` | Thaw it first |
| `This site does not support machine_freeze` | The site has no storage for it. Ask an admin |

## Related

- [Snapshots and backups](snapshots-and-backups.md)
- [`machine_update`](../reference/tools-core.md#machine-update)
- [`machine_freeze`](../reference/tools-machines.md#machine-freeze)
- [`machine_delete`](../reference/tools-core.md#machine-delete)
