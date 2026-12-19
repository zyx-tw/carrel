---
title: Pair and end sites
description: Let members connect their own hosts, approve each one, end a site at once, and restore without bringing it back.
type: task
audience: site admins
verified: v0.73.0, 2026-12-17
---

Private sites and remote lab sites connect to one public port of your site. It is off until you turn it on. Each host that
pairs waits for an admin.

## Before you begin

- The site has a public address, as `public` in the site file.
- `agent_nodes` is set: see [Connect nodes with an agent](connect-nodes.md).
- TCP 8444 and UDP 31300 of the public address are open in every firewall in front of it.

## Turn pairing on

1. Add this to the [site file](../reference/site-file.md):

   ```json
   "pairing_listener": true
   ```

2. Apply it from your workstation:

   ```sh
   python3 scripts/deploy-go.py --host root@pve1 --release {{version}}
   ```

3. Open the port in the firewall, on the first exit node:

   ```sh
   python3 scripts/bootstrap-platform.py --firewall
   ```

Carrel makes its own certificates for this. The key that signs the sites is in container 100 and in its
[backup](back-up-the-control-plane.md), and nowhere else.

## Verify

`curl -k -o /dev/null -w '%{http_code}\n' https://192.0.2.10:8444/` prints `404`: the listener answers. Then a member can
follow [Connect your own Proxmox host](../install/private-site.md).

## Approve a site

> List the waiting requests of everyone on Carrel.

That is `request_list` with `all`. Check the request first with `request_approve` and `dry_run`: it shows the person, the
node and the address that the request came from. Then approve it, or use `request_reject`.

The answer has the name of the site and its network, such as `10.1.0.0/16`. Neither is ever used again for another site.
A second site of the same person is called `alice-2`.

## End a site

`site_revoke` needs the name of the site twice:

> Run site_revoke for site alice with confirm alice on Carrel.

It works at once: the host cannot sign in any more, its tunnel goes away, and its names and ports close. Its machines stay
on the host, and Carrel keeps their records. To come back, the person pairs again and gets a new site.

## Restore the control plane

An old archive can say that a site is active, although you ended it later. After a [restore](back-up-the-control-plane.md#restore),
Carrel therefore holds every private site and remote lab site, and the log has `private_sites_held`. Add these steps:

1. When you put the files back, keep the `site-marks.json` that is in `/var/lib/carrel`. It has the numbers that are in use.
   On a new container 100, take `/var/lib/carrel-backups/site-marks.json` from the backup host.

2. Before you start Carrel, look for old tunnels on the first exit node:

   ```sh
   wg show wg-sites peers
   ```

   It prints nothing, or `No such device`. Remove one that is there with `wg set wg-sites peer <key> remove`.

3. After the deploy, run `site_revoke` again for each site that you ended after the archive.

4. Run `reconcile_run` with `restore_done`. The hold ends only when every node took part. If `release_missed_nodes` is in
   the result, fix those nodes and run it again.

A site that paired after the archive has to pair again.

## Roll back

Take `pairing_listener` out of the site file, then do steps 2 and 3 again. The port closes. Sites that are paired cannot
reach Carrel then, so end them first.

## If it fails

| What you see | Do this |
| --- | --- |
| `Pairing is not set up on this control plane` | `pairing_listener` is not in the site file, or the deploy did not run after the change |
| The host cannot reach port 8444 | Do step 3 of the first part, and check the firewall in front |
| `request_list` is empty | Use `all`. Without it, you see only your own requests |
| `claim answered 403 Forbidden: this site was revoked` on the host | You ended this site. The person has to pair again |
| `site_marks_offsite` in the approval is not `ok` | The [backup host](back-up-the-control-plane.md#if-it-fails) did not take the newest numbers |

## Related

- [Connect your own Proxmox host](../install/private-site.md)
- [Add a remote lab site](../install/remote-lab-site.md)
