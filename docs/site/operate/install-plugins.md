---
title: Install plugins
description: Give members snapshots, daily backups and frozen machines with the three plugins of each release.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

A plugin is a program that runs on your nodes and adds tools to Carrel. This page installs the three that
most sites want:

| Plugin | Members can |
| --- | --- |
| `snapshot` | Keep the state of a disk, and go back to it |
| `backup` | Have daily backups of a machine, the newest 7 kept |
| `freeze` | Put a stopped machine away, so it uses no disk and no quota |

## Before you begin

- A storage in Proxmox VE that holds backups, for `backup` and `freeze`. With more than one node it must
  be shared. `pvesm status --content backup` lists yours.
- On a Proxmox Backup Server: turn on **Verify New Snapshots** for the datastore, and give the account that
  Proxmox VE signs in with the role `DatastorePowerUser`.
- A workstation that can [apply the site file](turn-a-feature-on.md).

## Steps

1. Find the newest version of each plugin on the
   [releases page](https://github.com/zyx-tw/carrel-dist/releases): `snapshot-v...`, `backup-v...` and
   `freeze-v...`. Get the SHA-256 of each archive:

   ```sh
   curl -fsSL https://github.com/zyx-tw/carrel-dist/releases/download/snapshot-v0.4.0/SHA256SUMS
   ```

2. On the first exit node, add them to `/etc/carrel/site.json`. `agent_nodes` names every node:

   ```json
   "agent_nodes": ["pve1"],
   "plugins": [
     {
       "name": "snapshot", "version": "0.4.0", "network": true, "env_file": true,
       "url": "https://github.com/zyx-tw/carrel-dist/releases/download/snapshot-v0.4.0/snapshot.tar.gz",
       "sha256": "4c3b4f96b677bfb4e21031196636b6814d5bc47d112a0a9b09a9dcf264127c24"
     }
   ]
   ```

   Add `backup` and `freeze` in the same way.

3. On every node, give each plugin its Proxmox VE token. Run these in the `scripts` directory of the
   release:

   ```sh
   python3 configure-snapshot-plugin.py
   python3 configure-backup-plugin.py --backup-storage backups --guest-storage local-lvm
   python3 configure-freeze-plugin.py --backup-storage backups --guest-storage local-lvm
   ```

   Each makes a token with only the rights that the plugin needs. To name the storages once for every
   node, put them in the site file instead, and run both scripts without flags:

   ```json
   "content_storage": {"backup": "backups", "frozen": "backups"}
   ```

   The machines' disks go to the site's `storage`. A flag still overrides the site file.

4. [Apply the site file](turn-a-feature-on.md#steps). The nodes need no internet access: your workstation
   downloads each archive and checks it.

## On a lab zone

A lab zone's node takes nothing from your workstation, so it downloads the plugins itself:

1. Add the same `plugins` list to the zone's site file, the one you gave `install.sh`. `snapshot` needs
   nothing else.
2. On the zone's node, run step 3 for each plugin, in the `scripts` directory of the release.
3. Run `install.sh` with the same site file, `--agent-archive` and `--agent-sha256` again. It downloads each
   archive, checks it and installs the plugin. The node needs outbound HTTPS.

## Verify

`catalog_get` with `"detail": "full"` lists the tools under `plugins`, and `machine_freeze` is available.
Take a [snapshot](../use/snapshots-and-backups.md) of a machine of your own.

## Upgrade a plugin

Change `version`, `url` and `sha256`, and apply the file. If the new version does not answer, the old one
comes back and the deploy fails.

## Roll back

Take the plugin out of `plugins` and apply the file. Its tools disappear, and its data stays: add it again
to get both back. First thaw the frozen machines and turn backups off, because nobody can do it
without the plugin.

## Limits

- Each plugin gets at most 512 MB of memory and one CPU. `memory_max`, `cpu_quota` and `tasks_max` in its
  entry change that.
- Never delete a backup whose note starts with `carrel-` by hand. A frozen machine has no other copy.
- A machine with a backup schedule cannot be deleted, frozen or moved until its owner turns the schedule off.

## If it fails

| What you see | Do this |
| --- | --- |
| `No node reports the backup plugin now` | The plugin is not installed, or it does not run: `systemctl status carrel-plugin-backup` on the node |
| The tools are under `left_out` in `catalog_get` | The reason is beside them, such as a missing storage or a right that the token lacks |

## Other plugins

| Plugin | What it adds |
| --- | --- |
| [`hpc`](https://github.com/zyx-tw/carrel/blob/main/plugins/hpc/README.md) | Jobs on a GPU cluster with Slurm, and the results in S3 storage |
| [`meter`](https://github.com/zyx-tw/carrel/blob/main/plugins/meter/README.md) | An example that counts use by the month |
| [`tag`](https://github.com/zyx-tw/carrel/blob/main/plugins/tag/README.md) | An example that puts tags on machines |

Every plugin has a README with its settings, the rights of its token and notes for admins:
[`snapshot`](https://github.com/zyx-tw/carrel/blob/main/plugins/snapshot/README.md),
[`backup`](https://github.com/zyx-tw/carrel/blob/main/plugins/backup/README.md) and
[`freeze`](https://github.com/zyx-tw/carrel/blob/main/plugins/freeze/README.md).

## Related

- [Plugin problems](../troubleshooting/plugins.md)
- [Write a plugin](../plugins/write-a-plugin.md)
