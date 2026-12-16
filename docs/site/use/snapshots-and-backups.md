---
title: Snapshots and backups
description: Go back to an earlier state of a machine's disk, and keep 7 daily copies on other storage.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

| | Snapshot | Backup |
| --- | --- | --- |
| Use it | Before a risky change | Against a lost or broken disk |
| Made | When you ask, in seconds | Every day, and when you ask |
| Kept | Until you delete it | The newest 7 |
| Where | On the same storage as the disk | On the site's backup storage |

Both hold the disks and not the memory, so a program starts again after you go back.

## Before you begin

- [A machine](create-a-machine.md) of your own. The examples call it `demo`.
- A site with the snapshot or the backup plugin. Without it, your agent does not have these tools.

## Take a snapshot

1. Ask before the change:

   > Take a snapshot of demo called before-upgrade on Carrel.

   Your agent calls `snapshot_create`:

   ```json
   { "machine": "demo", "name": "before-upgrade" }
   ```

2. Make your change.
3. Delete the snapshot when the change is good. It takes more space as the disk changes:

   > Delete the snapshot before-upgrade of demo.

## Back up a machine every day

> Back up demo every day on Carrel, and make the first backup now.

Your agent calls `backup_enable`, then `backup_run`, both with the same arguments:

```json
{ "machine": "demo", "schedule": "daily" }
```

The machine keeps running. While the schedule exists, 7 times the size of the disk counts in
`backups_gb`.

## Verify

> Show the snapshots and the backups of demo.

`snapshot_list` shows your snapshot with `"state": "ready"`. `backup_list` shows each backup by its
time, such as `2026-12-16T11:02:02Z`.

## Roll back

> [!WARNING]
> Everything written to the disk since then is lost. The machine restarts.

To go back to a snapshot:

> Roll demo back to the snapshot before-upgrade.

`snapshot_rollback` takes the name of the snapshot again in `confirm`.

To go back to a backup, first delete the machine's snapshots. Then ask for the time that `backup_list`
shows:

> Restore demo from the backup of 2026-12-16T11:02:02Z.

`backup_restore` takes the time again in `confirm`.

## Turn backups off

> Stop the backups of demo.

> [!WARNING]
> `backup_disable` also removes every backup the machine has.

## If it fails

| The answer says | Do this |
| --- | --- |
| `confirm must equal snapshot name` | Repeat the name of the snapshot, not of the machine |
| `does not match pattern` for `name` | Use 2 to 32 lower-case letters, digits and dashes, and start with a letter |
| `Plugin backup refused the operation in its current state` | Read the cause after the colon: the machine has a snapshot, it changed since the backup, or no backup has that time. Put that right and ask again. The machine was not restarted |
| `Delete the machine's schedule daily first` | Turn backups off before you delete or freeze the machine |

## Limits

- A backup is at the same site as the machine. Keep your own copy of data you cannot lose.
- A restore needs the CPU, memory, disk and private networks that the machine had at the time.
- Your quota has a number of snapshots and their space. `quota_get` shows both.

## Related

- [Change, freeze and delete a machine](change-a-machine.md)
- [Tools for machines](../reference/tools-machines.md)
