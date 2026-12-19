---
title: Upgrade and roll back
description: Move a site to a newer release, let it upgrade itself at night, and go back to the release before.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

The `carrel` command on the first exit node installs releases one at a time, in order. It never skips
one. Each install keeps a copy of the database, and puts the old release back when the new one does not
pass its health check.

## Before you begin

- You have a root shell on the first exit node.
- Read the [release notes](https://github.com/zyx-tw/carrel-dist/releases) of every release you will pass. A
  release that changes the database says so, and that makes going back cost more: see
  [Roll back](#roll-back).
- Long operations, such as a freeze or an import, are finished.

The site is away for a short time during each install. Machines keep running.

## Steps

1. See what would be installed:

   ```sh
   carrel upgrade check
   ```

   It prints the running release and the ones after it:

   ```
   carrel v0.72.1
   next, one at a time: v0.73.0
   ```

   `up to date` means that there is nothing to do.

2. Install them:

   ```sh
   carrel upgrade apply
   ```

   To stop at a release before the newest, name it: `carrel upgrade apply --to v0.73.0`. The last line
   is `upgraded: v0.72.1 -> v0.73.0`.

## Verify

```sh
carrel status
carrel tool node_list
```

The first prints the new release and `answers`, such as `carrel v0.73.0: answers`. In the second, `stale_nodes` is empty: every node runs
the programs of this release.

## Let the site upgrade itself

A timer on the first exit node looks for a release every hour. It does nothing until you turn it on:

```sh
carrel tool upgrade_update '{"auto": true, "window": "03:00-05:00"}'
```

The window is in the host's local time. Inside it, the timer installs one release an hour. `carrel
status` shows the setting and the last result, and `{"auto": false}` turns it off.

After a release fails, or after you roll one back, the timer stops. It starts again when a person runs
`carrel upgrade apply`.

## Roll back

This undoes the upgrade that installed the running release:

```sh
carrel upgrade rollback
```

It puts back the programs and the configuration of the release before, on every node, and waits until
that release is healthy. Run it again to go back one more upgrade.

When the upgrade changed the database, the command stops and changes nothing. The older release cannot
read the new database, so you have to choose:

> [!WARNING]
> `--database` also puts back the copy of the database from before the upgrade. Everything that people
> did on the site since then is lost: a machine they made is still on the host, and Carrel no longer
> knows it.

```sh
carrel upgrade rollback --database
```

## If it fails

| The message | Cause and fix |
| --- | --- |
| `is not a published release newer than` | `--to` names a release that does not exist, or one you already have. `carrel upgrade check` lists the ones you can name |
| `moved the database from schema version` | The upgrade changed the database. See [Roll back](#roll-back) |
| `kept no previous node programs: it was a first install` | There is no older release to go back to on this host |
| `held:` in `carrel status` | That release failed or was rolled back. Read its notes, then run `carrel upgrade apply` |

## Limits

- The service host is not part of this upgrade. [Upgrade it](install-a-service-host.md#upgrade-it) after the site.
- A private site and a remote lab site are not part of this upgrade. Upgrade them after the site, one at a time,
  as [Connect your own Proxmox host](../install/private-site.md#upgrade) says. They keep working while they are one release
  behind, and `stale_nodes` in `node_list` names the remote lab sites. Only its owner sees a private site.
- `--to` is for a release that is published. To install a build of your own, use
  `deploy-go.py --artifacts <directory>` from your workstation. `/healthz` then says `"release": false`, and
  the next `install.sh --release` installs that release again.

## Related

- [`upgrade_update`](../reference/tools-admin.md#upgrade-update)
- [`node_list`](../reference/tools-admin.md#node-list)
- [Minimal install](../install/minimal-install.md)
