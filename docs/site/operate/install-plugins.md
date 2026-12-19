---
title: Install plugins
description: Give members snapshots, daily backups and frozen machines: ask your agent to install a plugin from the registry.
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
- `agent_nodes` in the site file names every node. Plugins run on agent nodes only.
- The first exit node reaches `raw.githubusercontent.com` and `github.com` over HTTPS.

## Steps

1. Ask your agent, signed in as an admin:

   > Install the backup plugin on Carrel. Back up to pbs, and restore to local-lvm.

   The agent calls `plugin_list`, then `plugin_create` with `dry_run`. The dry run shows the version, the
   Proxmox VE privileges that the plugin's token gets, and whether the plugin reaches the network.

2. Read the privileges, and tell the agent to go on. It calls `plugin_create` again with
   `"confirm": "backup"`:

   ```json
   {"plugin": "backup", "settings": {"backup_storage": "pbs", "guest_storage": "local-lvm"}, "confirm": "backup"}
   ```

   On the admin page the same is **Plugins**, then **Install** on the plugin's row.

3. Wait a minute or two. The first exit node downloads the archive, checks it against the registry's
   SHA-256, gives the token on every agent node, adds the plugin to `/etc/carrel/site.json` and starts it.

Install `snapshot` and `freeze` the same way. `snapshot` takes no settings.

## Verify

`plugin_list` shows the plugin as `installed`, with the version that the nodes run under `running`.
`catalog_get` with `"detail": "full"` lists its tools under `plugins`. Take a
[snapshot](../use/snapshots-and-backups.md) of a machine of your own.

## Upgrade a plugin

When `plugin_list` shows `update_available`, call `plugin_create` again with the same settings. If the new
version does not answer, the old one keeps running, and `last` says why.

## Roll back

Ask for `plugin_delete` with `"confirm"` set to the plugin's name. Its tools disappear, its token goes, and
its data stays: install it again to get both back. First thaw the frozen machines and turn backups off,
because nobody can do it without the plugin.

## Without the registry

A plugin that the registry does not list, or a site with no access to GitHub, still uses the site file:

1. Add the plugin to `plugins` in `/etc/carrel/site.json` on the first exit node:

   ```json
   {
     "name": "snapshot", "version": "0.4.0", "network": true, "env_file": true,
     "url": "https://github.com/zyx-tw/carrel-dist/releases/download/snapshot-v0.4.0/snapshot.tar.gz",
     "sha256": "4c3b4f96b677bfb4e21031196636b6814d5bc47d112a0a9b09a9dcf264127c24"
   }
   ```

2. On every node, run the plugin's token script in the `scripts` directory of the release, such as
   `python3 configure-backup-plugin.py --backup-storage pbs --guest-storage local-lvm`.
   To name the storages once for every node, put `"content_storage": {"backup": "pbs", "frozen": "pbs"}` in
   the site file and run the scripts without flags. The machines disks go to the sites `storage`.
3. [Apply the site file](turn-a-feature-on.md#steps).

To read another registry, set `"plugin_registry"` in the site file to the https address of its
`registry.json`. Its `registry.schema.json` must sit beside it.

On a remote lab site, add the same `plugins` list to the remote site's site file, run step 2 on the remote site's node, and run
`install.sh` again. The node downloads each archive itself.

## Limits

- Each plugin gets at most 512 MB of memory and one CPU. `memory_max`, `cpu_quota` and `tasks_max` in its
  entry change that.
- Never delete a backup whose note starts with `carrel-` by hand. A frozen machine has no other copy.
- A machine with a backup schedule cannot be deleted, frozen or moved until its owner turns the schedule off.

## If it fails

| What you see | Do this |
| --- | --- |
| `No node reports the backup plugin now` | The plugin is not installed, or it does not run: `systemctl status carrel-plugin-backup` on the node |
| `plugin_list` shows `failed` | `last.detail` says why. `journalctl -u carrel-plugins` on the first exit node has the whole run |
| `does not match the registry's sha256: nothing changed` | The archive at the url is not the one the registry lists. Nothing changed on the site |
| The tools are under `left_out` in `catalog_get` | The reason is beside them, such as a missing storage or a right that the token lacks |

## Other plugins

| Plugin | What it adds |
| --- | --- |
| [`hpc`](https://github.com/zyx-tw/carrel/blob/main/plugins/hpc/README.md) | Jobs on a GPU cluster with Slurm, and the results in S3 storage. In the registry; write its `/etc/carrel/plugins/hpc.env` on every node first, as its README says |

`tag` and `meter` are examples for plugin authors, not plugins to install: they have no release.
Machine labels come from `machine_labels_update`. See [Write a plugin](../plugins/write-a-plugin.md).

Every plugin has a README with its settings, the rights of its token and notes for admins:
[`snapshot`](https://github.com/zyx-tw/carrel/blob/main/plugins/snapshot/README.md),
[`backup`](https://github.com/zyx-tw/carrel/blob/main/plugins/backup/README.md) and
[`freeze`](https://github.com/zyx-tw/carrel/blob/main/plugins/freeze/README.md).

## Related

- [Plugin problems](../troubleshooting/plugins.md)
- [Write a plugin](../plugins/write-a-plugin.md)
