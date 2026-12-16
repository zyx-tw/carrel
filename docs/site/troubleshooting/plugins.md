---
title: Plugin problems
description: What to do when a plugin's tools are missing, or a snapshot, a backup or a frozen machine does not finish.
type: troubleshooting
audience: site admins
verified: v0.73.0, 2026-12-16
---

Start on the node. `node_list` with `"node": "pve1"` and `"detail": "full"` shows every plugin there, and the reason when
one cannot run. Its log is `journalctl -u carrel-plugin-snapshot`.

## The tools of a plugin are missing

- **Cause**: no node can run the plugin, or its tools have names that Carrel uses. `catalog_get` with
  `"detail": "full"` has the reason under `left_out`.
- **Fix**: do what the reason says. A right that the token lacks comes back when you run the plugin's
  `configure-<name>-plugin.py` again. Then connect your agent again, because it read the tools when it connected.
- **Verify**: `catalog_get` lists the tools under `plugins`.

## `Plugin snapshot on node pve1 did not answer`

- **Cause**: the plugin stopped in the middle of its work. With `"machine_left_stopped": true`, the machine is off and
  Carrel leaves it off, because the plugin may still write to its disk.
- **Fix**: see why the plugin does not answer. `systemctl restart carrel-plugin-snapshot` on the node starts it again,
  and it goes on where it was. Then call `operation_retry` with the ID of the operation.
- **Verify**: the operation is done, and the machine runs again.

## `A plugin operation on this machine may still be running`

- **Cause**: the problem above is not solved yet. Until then, Carrel refuses everything else on the machine.
- **Fix**: call `operation_retry` with the ID of the old operation.
- **Verify**: `machine_power` can start the machine.

If the retry fails each time, an admin can give up on the operation. First look at the machine on its node:
`qm status <VMID>`, and `qm config <VMID>` for a `lock`. Then:

```sh
carrel tool machine_unfence '{"tenant": "alice", "machine": "demo", "confirm": "demo"}'
```

It refuses while Proxmox VE still works on the machine. The machine stays off until somebody starts it, and the old
operation cannot go on any more. After a `snapshot_rollback`, the disk can be in either state: look at its files.

## A plugin stays at its old version after a deploy

- **Cause**: the new version did not answer, so the node went back to the old one, and the deploy failed.
- **Fix**: read `journalctl -u carrel-plugin-<name>` on the node. Put the old version back in the site file, or correct
  the new one.
- **Verify**: `node_list` shows the version that the site file has.
