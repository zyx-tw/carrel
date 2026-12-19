---
title: Add a remote lab site
description: Run a Proxmox VE host in another room or building as a remote lab site of your site, for the tenants you choose.
type: task
audience: site admins
verified: v0.76.3, 2026-12-18
---

A remote lab site is a host of yours that is too far away to join the Proxmox VE cluster. It connects to the site through one
WireGuard tunnel, and members place machines on it by its name. When the host is in the same network, [add a node](add-a-node.md)
instead.

| | Node | Remote lab site | Private site |
| --- | --- | --- | --- |
| Who can use it | Everyone | The tenants you choose | Its owner |
| Where it is | The same network | Anywhere | Anywhere |
| Moving a machine there | `machine_migrate` | Not possible | Not possible |
| Public ports for its machines | Yes | Yes, on the site's public address | After an approval |
| Names | Yes | Yes, through the site's HTTPS gateway | After an approval |
| Virtual and public addresses | Yes | No | No |
| Snapshots, frozen machines, backups | Yes | No: the remote site runs no plugins | No |
| Services and image import | Yes | No | No |
| Database branches | On ZFS | No, unless the host's guest storage is ZFS | No |

`catalog_get` lists what each remote site lacks under `features`, with the reason. A request for it is refused at once.

## Before you begin

- [Pairing](../operate/pair-sites.md) is on.
- A host that meets the list in [Connect your own Proxmox host](private-site.md#before-you-begin).
- A name for the remote site, which you cannot change later. Name it after the place, with a letter, such as `lab-b`.

## Steps

1. Do steps 1 to 4 of [Connect your own Proxmox host](private-site.md#steps) on the host. The site file has
   `"private": true` here too.

2. As an admin, ask your agent for the code:

   > Run site_pair with remote_lab_site lab-b on Carrel.

3. On the host, pair with that code, as in step 6 of that page. Leave it running.

4. [Approve the request](../operate/pair-sites.md#approve-a-site). When the host prints `paired`, run
   `systemctl start carrel-agent` on it.

5. A new remote site is closed. Open it, for some tenants or for all:

   > Run site_access_update for lab-b with mode limited and tenants alice on Carrel.

   With `mode` `open`, every tenant can use it.

## Verify

`node_list` shows the node as `s<number>-<name>`, with `"connected": true`. As a member of one of those tenants:

> Make a small machine called far1 on lab-b on Carrel.

It gets an address such as `10.2.1.12`, and answers from the member's other machines. Like a machine at home, it gets
an SSH port on the site's public address, and `port_create` opens more. The machine sees `10.200.0.5` as the source of
those connections, not the client's address. `domain_create` gives it a name, which the site's HTTPS gateway
serves; the machine sees `10.200.0.2` as the source. A request without a site still makes the machine at home.

In the console, the New machine form has a Site list when the member may use more than one site. `capacity_get`
lists the room on each of those sites under `sites`.

## Upgrade the remote site

After each upgrade of the site, upgrade the remote site's host with the same release, on the host, in the directory of the
site file:

```sh
tag=vX.Y.Z
curl -fsSLO https://github.com/zyx-tw/carrel-dist/releases/download/$tag/carrel-$tag-linux-amd64.tar.gz
tar xzf carrel-$tag-linux-amd64.tar.gz
carrel-$tag-linux-amd64/scripts/install.sh --site site.json \
  --agent-archive carrel-$tag-linux-amd64.tar.gz --agent-sha256 <its line in the release's SHA256SUMS>
```

`node_list` then shows the remote site's node at the new version, and `stale_nodes` no longer names it.

## Roll back

To stop new machines, use `site_access_update` with `mode` `limited` and no tenants. To take the remote site away,
[end the site](../operate/pair-sites.md#end-a-site).

## If it fails

| What you see | Do this |
| --- | --- |
| `Unknown site lab-b; this tenant can use lab` | The remote site is closed for this tenant. Do step 5 |
| The machine is there, but does not answer | Wait for the tunnel. `wg show wg-sites` on the first exit node has a `latest handshake` when it is up |
| The SSH port does not answer, and the machine does from inside | Upgrade the first exit node and the remote site's node to this release: both must forward the remote site's ports |

## Related

- [Pair and end sites](../operate/pair-sites.md)
- [Upgrade and roll back](../operate/upgrade.md)
