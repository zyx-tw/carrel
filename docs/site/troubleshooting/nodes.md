---
title: Node problems
description: What to do when node_list names a node, or when a node takes no more machines.
type: troubleshooting
audience: site admins
verified: v0.73.3, 2026-12-17
---

Start with `node_list`. It has three lists of nodes that need you. With `"node": "pve1"`, it shows one node, and the
machines on it with the largest first.

## A node is in `degraded_nodes`

- **Cause**: a service of Proxmox VE on the node does not run: `pve-cluster`, `pvestatd`, `pve-firewall`, `corosync` or
  `proxmox-firewall`. With `"detail": "full"`, `inventory.services` says which.
- **Fix**: start it on the node, such as `systemctl start pvestatd`. A service that failed at the start of the computer
  stays down until you do. `journalctl -u pvestatd` has the reason.
- **Verify**: `degraded_nodes` is empty.

## A node is in `stale_nodes`

- **Cause**: its programs are from another release than the control plane. An upgrade did not reach it, or it is a
  remote lab site that you did not upgrade yet. Private sites are never in the list.
- **Fix**: upgrade a [remote lab site](../install/private-site.md#upgrade) on its own host. For another node, run
  the [upgrade](../operate/upgrade.md) again.
- **Verify**: `stale_nodes` is empty.

## `Node admission limit`

- **Cause**: no node has room for the request. `dimension` says what is missing, such as `disk_gib`, and `remaining` how
  much there is. Carrel keeps a part of the memory and of the disk free.
- **Fix**: delete what nobody needs, ask for a smaller machine, or [add a node](../install/add-a-node.md). You can also make
  the pool larger. On an LVM thin pool with free space in its group: `lvextend -L +50G pve/data`.
- **Verify**: `node_list` shows more under `remaining`.

Carrel stops all growth on a node when its storage is more than 80 percent full. `capacity_get` then has
`storage_watermark`: `warning` from 70 percent, `blocked` from 80 and `critical` from 85.

## The storage is almost full, but `lvs` shows free space

- **Cause**: an LVM thin pool also has a part for its own records, the metadata. When that is full, every write stops.
  `capacity_get` with `"detail": "full"` shows it as `thin_metadata_used`, where 1 is full.
- **Fix**: make it larger before it reaches 0.8: `lvextend --poolmetadatasize +1G pve/data`.
- **Verify**: `thin_metadata_used` is lower.

When `thin_metadata_readable` is `false`, Carrel cannot read the pool and stops all growth. Run `lvs` on the node to see
why.

## Related

- [`node_list`](../reference/tools-admin.md#node-list)
- [Network and SSH problems](network-and-ssh.md)
