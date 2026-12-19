---
title: Connect your own Proxmox host
description: Make a Proxmox VE host at home or in your office a private site, with machines that only you can use.
type: task
audience: members with a Proxmox VE host
verified: v0.73.0, 2026-12-17
---

A private site is your own Proxmox VE host, connected to the Carrel that you already use. You make machines on it with
the same agent, and they reach your other machines. The host can be behind a home router: it needs no public address.
Nobody else gets machines on it.

## Before you begin

- The admin has turned on [pairing](../operate/pair-sites.md), and you have a personal tenant. Each person can have one
  private site at a time.
- A host with Proxmox VE 9, a bridge such as `vmbr0`, and a ZFS pool or an LVM thin pool. `pvesm status` lists it as
  `zfspool` or `lvmthin`.
- A right clock on the host, and a way out to the internet.

## Steps

Run the commands as root on the host.

1. Get the release that your Carrel runs. `/healthz` on its address shows the version:

   ```sh
   mkdir -p /root/carrel && cd /root/carrel
   tag={{version}}
   base=https://github.com/zyx-tw/carrel-dist/releases/download/$tag
   curl -fsSLO $base/carrel-$tag-linux-amd64.tar.gz
   curl -fsSLO $base/SHA256SUMS
   sha256sum -c SHA256SUMS
   tar xzf carrel-$tag-linux-amd64.tar.gz
   ```

2. Get the image for virtual machines:

   ```sh
   p=/var/lib/carrel/prepared/$tag; install -d -m 700 $p
   for f in debian-13-minimal.SHA256SUMS debian-13-minimal.json debian-13-minimal.qcow2.zst; do
     curl -fsSL -o $p/$f $base/$f
   done
   (cd $p && sha256sum -c --strict debian-13-minimal.SHA256SUMS && zstd -df --rm debian-13-minimal.qcow2.zst)
   ```

3. Describe the host in `site.json`. `name` is what `hostname -s` prints:

   ```json
   {
     "site": "home",
     "private": true,
     "storage": "local-lvm",
     "underlay_interface": "vmbr0",
     "nodes": [{"name": "pve", "address": "192.168.1.20"}]
   }
   ```

4. Install:

   ```sh
   sum=$(awk '/linux-amd64.tar.gz/{print $1}' SHA256SUMS)
   carrel-$tag-linux-amd64/scripts/install.sh --site site.json \
     --agent-archive carrel-$tag-linux-amd64.tar.gz --agent-sha256 "$sum" \
     --prepared-dir $p --image debian-13-minimal
   install -m 644 $p/templates.json /etc/carrel/templates.json
   ```

   It ends with `install.sh: pve is installed.`

5. Ask your agent for a pairing code:

   > Run site_pair on Carrel.

   The answer has `token`, `pairing_url` and `ca_sha256`. The token works once, for 1 hour.

6. Pair the host. Put the token in a file called `token`, and the other two values in the command:

   ```sh
   /usr/local/lib/carrel/carrel-agent -pair <pairing_url> -ca-sha256 <ca_sha256> -node pve < token
   ```

   It prints `pair_waiting`. Leave it running, and ask an admin to approve the site. Then it prints `paired` and stops.
   If you closed it before that, run it again with the same token.

7. Start the agent, and delete the token:

   ```sh
   systemctl start carrel-agent
   rm token
   ```

The connection to Carrel comes up in a few minutes. For containers, also download their template, such as
`pveam download local debian-13-standard_13.6-1_amd64.tar.zst`.

## Verify

Your site has your name, such as `alice`. Make a machine there:

> Make a small machine called home1 on Carrel, on the site alice.

It gets an address such as `10.1.1.11`. Your other machines reach it at that address.

## Open a machine to the internet

| How | What you do |
| --- | --- |
| On the address of your Carrel | `request_create` with kind `port` or `domain`, the machine and the port, and after the approval `port_create` or `domain_create`. The machine sees `10.200.0.5` or `10.200.0.2`, not the address of the visitor |
| On the public address of your own host | [Your own address](#your-own-address), below. No approval, and no traffic through Carrel |
| On your router | Forward the port there yourself. `port_create` with `address` only writes it down, so that `port_list` shows it |

### Your own address

The host has to hold the public IPv4 address itself: `ip -4 address show` lists it. Nothing else on it may use TCP 80 and
443, and your firewalls have to let them in. The site must have 1 node.

1. Add the address to `site.json`, then do the install of step 4 again:

   ```json
   "own_address": {"address": "192.0.2.61"}
   ```

2. Ask your agent for `port_list`. Wait until `own_address` has the state `verified`.

3. For a port, ask for `port_create` with the `address` and a `public_port`. The machine sees the visitor's address.

4. For a name, add two records at the DNS provider of your domain. `domain_create` with `dry_run` shows them:

   | Type | Name | Value |
   | --- | --- | --- |
   | A | `app.example.net` | Your address. Have no AAAA record |
   | TXT | `_carrel-owner.app.example.net`, or `_carrel-owner.example.net` for all names under it | `carrel-tenant=<your tenant>` |

   Then ask for `domain_create` with `name`, `address`, `machine` and `target_port`. The certificate comes from Let's
   Encrypt in about a minute.

To stop, take `own_address` out of `site.json` and install again. Reports of abuse about this address go to your own
provider.

## Upgrade

After your Carrel has a new release, do steps 1 and 4 again with its version. You do not pair again. The install ends with
`The node is paired and its agent runs the new programs`.

## Roll back

Ask an admin to [end the site](../operate/pair-sites.md#end-a-site). Your machines stay on the host and keep running,
but Carrel no longer manages them. To take Carrel off the host, install Proxmox VE again.

## If it fails

| What you see | Do this |
| --- | --- |
| `time: the clock is ... s ahead` or `behind` | Correct the clock, then run the install again |
| `Unknown site ...; this tenant can use lab, alice` | The name of the site is wrong. The message has the right ones |
| `/etc/carrel must be a directory of this user that no group or other user can write` | Run `chmod 0755 /etc/carrel`, then pair again with the same token |
| `must be a ZFS pool (zfspool) or an LVM thin pool (lvmthin)` | Choose another `storage` |
| `install.sh` says that `authorized_keys` is not the cluster's file | Append its lines to `/etc/pve/priv/authorized_keys`, then run `ln -sf /etc/pve/priv/authorized_keys /root/.ssh/authorized_keys` |
| `prepared Debian minimal template is not installed` | Do the last line of step 4 again |
| `claim answered 403 Forbidden` in `journalctl -u carrel-agent` | An admin ended the site. Start again at step 5 |
| `own_address` is `refused` | The address is private, or one of your Carrel's |
| `own_address` is `unverified` | TCP 80 does not reach this host, or another program has it. `reason` says more |
| `The domain is not proven yours` | The TXT record is missing, or DNS does not serve it yet |
| `Port 8006 belongs to the site's host` | Choose another `public_port` |
| A name does not answer | `journalctl -u carrel-entry` on the host has the answer of Let's Encrypt |

## Related

- [Open a port](../use/open-a-port.md)
- [Publish a web service](../use/publish-a-web-service.md)
- [The keys of the site file](../reference/site-file.md)
