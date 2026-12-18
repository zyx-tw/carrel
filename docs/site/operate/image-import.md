---
title: Let members import images
description: Add the container that downloads a member's image or ISO, away from the control plane and the nodes.
type: task
audience: site admins
verified: v0.78.0, 2026-12-18
---

With image import, a member can make a machine from their own disk image or ISO. A container of its own, 103,
downloads the file, so a bad file never reaches the control plane.

## Before you begin

- The ID 103 is free on the first exit node.
- The storage `local` has room for the files. Each is at most 20 GB, and each member can keep 20 GB.
- A workstation that can [apply the site file](turn-a-feature-on.md).

## Steps

1. On the first exit node, add this key to `/etc/carrel/site.json`, and to
   [`config.json`](change-the-configuration.md) too:

   ```json
   "fetch": true
   ```

2. Restart Carrel, and ask your agent to reconcile, so the node makes the fetch network `t255`:

   ```sh
   pct exec 100 -- systemctl restart carrel
   ```

   > Run reconcile_run on Carrel.

   `ip link show t255` on the first exit node then shows it.

3. In the `scripts` directory of the release, update the network and make the container. `admin.pub` is
   your SSH public key:

   ```sh
   python3 install-network.py --site /etc/carrel/site.json
   python3 bootstrap-platform.py --admin-key admin.pub
   ```

   Without `t255`, `pct create 103` fails with `bridge 't255' does not exist`.

4. [Apply the site file](turn-a-feature-on.md#steps). This installs the program in the container.

## On a lab zone

A lab zone runs its own fetcher, on its first node. It downloads through the zone's own uplink, as the
zone's machines do, and the files stay on that node's `local` storage.

1. Add `"fetch": true` to the zone's site file, the one you gave `install.sh`. The zone needs no change in
   `config.json`.
2. Run `install.sh` with the same site file, `--agent-archive` and `--agent-sha256` again. It stops with
   `the fetch network t255 is not there yet`.
3. As an admin, run `reconcile_run`. The zone's node makes the fetch network.
4. Run `install.sh` once more. It makes CT 103 in that network.

`catalog_get` then shows `image_import` available on the zone.

## Verify

`pct status 103` prints `status: running`. Then
[import an ISO](../use/install-from-an-iso.md).

## Roll back

Set `"fetch": false` in both files, and apply them. Images that members imported stay.

## If it fails

| What you see | Do this |
| --- | --- |
| `This site does not support image_import` | `fetch` is not `true` in `config.json`, or Carrel did not restart |

## Related

- [Turn a feature on](turn-a-feature-on.md)
- [Install from an ISO](../use/install-from-an-iso.md)
