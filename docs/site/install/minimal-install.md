---
title: Minimal install
description: Turn one Proxmox VE host into a Carrel site that people and their agents can sign in to.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

You run these steps in a root shell on the host. At the end, the host has the control plane in
container 100, the HTTPS gateway in container 101, and an image to make machines from.

To install on a blank machine with no shell, use a
[USB stick](../../operator-handbook.md#install-from-a-stick) instead.

## Before you begin

- A host with Proxmox VE 9, and no guests with the IDs 100 and 101.
- Guest storage on it: a ZFS pool or an LVM thin pool. The Proxmox VE installer makes one called
  `local-lvm`. `pvesm status` lists yours, with the type `zfspool` or `lvmthin`.
- A public IPv4 address for the host, with its gateway and its VLAN. Without one, see
  [No public address](../../../sites/example/README.md#no-public-address).
- A DNS name for the site, such as `carrel.example.org`, in a zone you control.
- A certificate for that name, or a Cloudflare API token that edits the zone.
- Your SSH public key in a file called `admin.pub`.

## Steps

1. Get the release and check it:

   ```sh
   mkdir -p /root/carrel && cd /root/carrel
   tag={{version}}
   base=https://github.com/zyx-tw/carrel/releases/download/$tag
   curl -fsSLO $base/carrel-$tag-linux-amd64.tar.gz
   curl -fsSLO $base/SHA256SUMS
   sha256sum -c SHA256SUMS
   tar xzf carrel-$tag-linux-amd64.tar.gz
   ```

   `sha256sum` prints the name of the archive and `OK`. Stop if it does not.

2. Describe the host and its network in `cluster.json`. `nodes[].name` is what `hostname -s` prints:

   ```json
   {
     "site": "lab",
     "storage": "local-lvm",
     "underlay_interface": "vmbr0",
     "nodes": [{"name": "pve1", "address": "10.0.10.11"}],
     "exit_nodes": ["pve1"],
     "public": {"address": "192.0.2.10/24", "gateway": "192.0.2.1", "vlan": 100}
   }
   ```

3. Write the control plane's settings in `config.json`, with the same `site` and node name:

   ```json
   {
     "origin": "https://carrel.example.org",
     "domain": "example.org",
     "database": "/var/lib/carrel/carrel.db",
     "site": "lab",
     "public_address": "192.0.2.10",
     "nodes": [{"name": "pve1", "target": "pve1"}]
   }
   ```

   This site signs people in itself, with [Carrel accounts](../operate/carrel-accounts.md). To use an
   [identity provider](../../operator-handbook.md#identity-provider) of your own, add `issuer` and `oidc`.

   If the DNS zone is at Cloudflare, also add `cloudflare_zone` (the zone's ID) and
   `cloudflare_token`. Carrel then writes the DNS record and gets the certificate, and you skip steps
   6 and 7.

   Every 5 minutes, a site tells `carrel.zyx.tw` its address, version, health, certificate expiry and
   capacity. Add `"report_to": "off"` if you do not want that.

4. Check the settings, then look at what the install would do:

   ```sh
   carrel-$tag-linux-amd64/dist/carrel -check-config -config config.json
   CARREL_DRY_RUN=1 carrel-$tag-linux-amd64/scripts/install.sh --site cluster.json \
     --admin-key admin.pub --release $tag --config config.json
   ```

   The first command prints `{"configuration":"ok"}`. The second prints each change and makes none, and
   ends with `install.sh: pve1 is installed.`

5. Install:

   ```sh
   carrel-$tag-linux-amd64/scripts/install.sh --site cluster.json \
     --admin-key admin.pub --release $tag --config config.json
   ```

   It takes a few minutes. The last line is `install.sh: pve1 is installed.` It is safe to run again: it
   repairs what is missing and leaves the rest alone.

6. Point the name at the public address in your DNS. `getent hosts carrel.example.org` then prints
   that address.

7. Give Carrel the certificate. `fullchain.pem` and `privkey.pem` are in the current directory:

   ```sh
   live=/var/lib/carrel/certificates/live/_origin
   pct exec 100 -- install -d -o carrel -g carrel -m 0700 /var/lib/carrel/certificates \
     /var/lib/carrel/certificates/live $live
   pct push 100 fullchain.pem $live/fullchain.pem --user carrel --group carrel --perms 0644
   pct push 100 privkey.pem $live/privkey.pem --user carrel --group carrel --perms 0600
   carrel tool reconcile_run '{}'
   ```

   The last command sends it to the gateway. Carrel does not renew a certificate you place: do this
   step again before it ends.

8. Give the first admin, `root`, a password of 12 characters or more. The command reads it from the
   keyboard and does not show it:

   ```sh
   IFS= read -rs pw && printf '%s\n' "$pw" | pct exec 100 -- /usr/local/bin/carrel \
     -config /etc/carrel/config.json -root-password; unset pw
   ```

   It prints the account, with `"username":"root"` and `"state":"active"`.

## Verify

From another computer:

```sh
curl -s https://carrel.example.org/healthz
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://carrel.example.org/mcp
```

The first prints one line with `"status":"ok"` and the version. The second prints `401`, which means
that the address for agents asks for a sign-in. After the install this can take a minute.

Then [connect your agent](../use/connect.md), sign in as `root` and ask it to run `whoami`. The answer
has `"admin": true`.

## Roll back

There is no uninstall. The install changes the host's network, its firewall and its package sources, so
install Proxmox VE again to get a clean host. On a host that is a virtual machine itself, take a
snapshot before step 5.

## If it fails

| The message | Cause and fix |
| --- | --- |
| `is not in the site file; add it under nodes first` | The name under `nodes` is not this host's. Use what `hostname -s` prints |
| `must be a ZFS pool (zfspool) or an LVM thin pool (lvmthin)` | `storage` names another type of storage. Pick one from `pvesm status` |
| `the first exit node needs --admin-key` | Give your public key file with `--admin-key` |
| `{"configuration":"ok"}` does not come | [Configuration errors](../troubleshooting/configuration.md) has the messages |
| `Use at least 12 characters.` | The password for `root` is too short |
| `curl` cannot connect after the install | The gateway has no certificate yet. Do step 7, or wait a minute when Carrel gets the certificate |

## Limits

- One host has no spare: when it is off, the site is off.
- Every optional feature is off. [Turn a feature on](../../operator-handbook.md#turn-a-feature-on) has
  the list, and [Install a site](../../operator-handbook.md#install-a-site) adds more hosts.

## Related

- [Carrel accounts](../operate/carrel-accounts.md)
- [Upgrade and roll back](../operate/upgrade.md)
- [config.json reference](../reference/config.md)
- [The keys of cluster.json](../../../sites/example/README.md#clusterjson)
