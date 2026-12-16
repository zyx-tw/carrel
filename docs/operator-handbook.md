# Operator handbook

For anyone who runs a carrel site: install it, upgrade it, back it up and configure it. Start with
[Minimal install](site/install/minimal-install.md); the sections after it are the reference. WinLab's own values
are in [B09](#b09).

## Templates and node configuration

Prepared VM templates move operating-system updates and base-package installation out of the member
creation path. On the sandbox, use `scripts/prepare-template.py` with a verified vendor qcow2 and its
SHA-256. Select `debian-13-minimal` for the minimal environment, or `debian-13` / `ubuntu-24.04`
for the development environment with the verified official Node.js archive. Preparation discovers
the actual ext4 root partition, preserves its numbering, retains security updates, removes machine
identity and SSH keys, and emits a hashed manifest. Copy the prepared image/manifest to the node,
then run `scripts/build-templates.py --prepared-dir <directory> --image debian-13-minimal --vmid-base <fresh-id>` there.
Repeat `--image` to import several images; omitting it retains the two-development-image workflow.
Allow at least 6 GiB of free image workspace plus space for the libguestfs appliance cache.
The script keeps libguestfs scratch files and its appliance cache in `<output-dir>/.guestfs`, so a
small shared tmpfs `/tmp` cannot fill halfway, and stops at once when the output directory has less
than 6 GiB free. It also stops with the fix when the host kernel is root-only (set `SUPERMIN_KERNEL`
to a readable copy). Before apt runs it checks that the appliance resolves the Debian mirror; when
`passt` gets no DHCP lease it retries with a task-local shim that selects libguestfs's SLIRP
fallback, without replacing the shared installation or resolver.
APT index failures abort preparation; a failed candidate must not be activated.
After verifying the candidates, pass their generated `templates.json` to
`scripts/deploy-go.py --artifacts <sandbox-built-directory> --templates <directory>/templates.json`.
The deployment merges candidates into the existing template map, validates immutable templates,
updates the catalog's installed-environment metadata, and retains rollback copies. The prepared
minimal template is required before activating 0.9.0; it never falls back to a development image.
Keep previous generations for rollback. Existing template IDs are never overwritten.
Each node keeps its own `templates.json` and imports the same prepared image at VMIDs from its own
block of 20 (PLAN 6.1), because a clone copies the template from the node's own guest storage.
`build-templates.py` refuses a VMID that exists on another node. The guest storage id is `storage`
in `/etc/carrel/node.json`, a ZFS pool or an LVM thin pool (`local-lvm`, what the
Proxmox installer makes on a disk without ZFS). Set it before `configure-reader.py` and template import. `configure-reader.py` creates the read-only
PVE API token that node-agent uses on every node; it lives in `/etc/pve/priv/carrel-reader.json`,
which the cluster shares and only root reads.
Several nodes are listed in `/etc/carrel/config.json` as
`"nodes": [{"name": "carrel01", "target": "carrel-node-01"}, ...]`, where `target` is a `Host` in
`/etc/carrel/ssh_config`. A new machine goes to the node that admits it with the most admission
memory left, and the new machines of one deployment share a node. Each machine record keeps its
node, and every machine request goes to that node. The first node must reconcile; the others catch
up on the next pass. The configuration also needs `origin` (default `https://carrel.<domain>`),
`issuer` and `database`, and `"public_address": "<IPv4>"` on a site with a public address; it is decoded into a typed `Config` at startup, so a misspelt or unknown key stops
the control plane with an error instead of acting as an empty value (`internal/carrel/config.go`
lists every key and its default). The
first node terminates TLS and publishes ports on that address. The control plane issues carrel's
own certificate (live pair `_origin` under `certificate_dir`) through DNS-01. A DNS record points at
the public address only after the gateway confirmed it holds the matching certificate.
New VM disks are full clones on the guest storage (only written blocks use space on ZFS), so they migrate directly. Requested extra packages still
refresh APT and install during initialization. Daily unattended security updates stay enabled.
Without a prepared manifest, the original templates retain their first-boot package installation.

## Install a site

`scripts/install.sh` runs steps 1 to 3 below on one host, in order. Run it as root from a checkout
of this repository on each node:

```sh
# The first exit node: the network, then CT 100 and CT 101.
scripts/install.sh --site sites/<site>/cluster.json --admin-key admin.pub
# Every other node: join the first node's Proxmox cluster, then the network.
scripts/install.sh --site sites/<site>/cluster.json --join <first node>
```

- The host must be listed under `nodes` in the site file.
- Guest storage (`storage`, or `--storage`) must be a ZFS pool or an LVM thin pool, the same id on
  every node.
  - On a thin pool the node cannot tell what a snapshot alone holds, so the snapshot quota and
    disk admission count each snapshot at the size of its disk.
  - A thin pool also has a metadata area that fills up apart from its data and stops every write
    when full. `capacity_get` reports it as `thin_metadata_used`, and the fuller of data and
    metadata sets the disk watermark. Grow it with `lvextend --poolmetadatasize` before it
    reaches 80 percent.
    When `lvs` gives no valid reading, growth stays blocked, `thin_metadata_used` is left out and
    `thin_metadata_readable` is `false` (in `capacity_get` with `detail=full`); telemetry sends `carrel.node.storage.metadata_unreadable`.
    Run `lvs` on the node to find out why.
- `--join` runs `pvecm add <node> --use_ssh 1` once, on a host with no guests.
  - Root on the joining host must reach `root@<node>` by that name without a prompt: its key in the
    node's `authorized_keys`, and the node's host key in its `known_hosts` under that name.
  - `pvecm add` exits 0 when it stops early, so `install.sh` checks for `/etc/pve/corosync.conf`.
- Root's `authorized_keys` must be the cluster's shared file, a link to `/etc/pve/priv/authorized_keys`.
  A host made from a cloud image before Proxmox was installed keeps its own file, and `install.sh`
  stops: append its lines to the shared file, without cloud-init's `no-port-forwarding,...` lines
  that refuse root, then make the link.
  - Afterwards, run `scripts/bootstrap-platform.py --firewall` on the first exit node.
  - Then run `install.sh` again on every other node with the new site file. Each node's
    `carrel_tenant_host` table accepts VXLAN and BGP only from the peers it was written with and
    drops the rest before `carrel_infra` sees them, so until then the new node's guests reach
    nothing on the old nodes.
- `--prepared-dir`, `--image` and `--vmid-base` pass through to `build-templates.py`.
  - With `--release` v0.30.0 or newer and no `--prepared-dir`, the image comes from the release
    and is checked against its `debian-13-minimal.SHA256SUMS`.
  - `--image-sums-sha256` names the SHA-256 that checksum file must have. The release serves the
    file and the image from one place, so only a digest from elsewhere says they are the ones
    meant. A host installed from a stick gets it from the install image.
  - Without `--vmid-base`, each image reuses this node's template of the same name, or takes the
    first VMID from 9010 that no node uses.
- `--release <tag>` installs that release on the first exit node; `--config` writes CT 100's
  `config.json` when it has none (v0.30.0 or newer).
- Running `install.sh` again repairs; on the first exit node it rewrites the infra firewalls.
- `CARREL_DRY_RUN=1` prints each change instead of making it.

With `--release` and `--config`, `install.sh` also does step 4 and installs the release, as in
[Minimal install](site/install/minimal-install.md). The steps one by one (PLAN 8.1):

1. Every node: copy `sites/<site>/cluster.json` to `/etc/carrel/site.json`, set `"storage"` in
   `/etc/carrel/node.json`, then run `scripts/install-network.py`. The site file's
   `content_storage` names the storage for CT templates (`vztmpl`), ISOs and imports; each kind
   defaults to `local`. A shared storage keeps one copy per site.
   `apt_mirrors` (`debian`, `ubuntu`) points new VMs and CTs at a package mirror;
   Debian's security archive stays upstream.
   `tenant_interface` and each node's `tenant_address` move the tenant network between nodes
   (EVPN peers and VXLAN) onto a separate device, such as a faster switch; management, SSH, the
   agents and the public VLAN stay on `underlay_interface`. Setting or removing them takes a rerun
   of `install-network.py` on every node, then `bootstrap-platform.py --firewall` on the first
   exit node. The first rerun moves every node's VTEP at once (the SDN is cluster wide), so tenant
   traffic between nodes stops until each node's firewall has caught up: rerun them back to back.
2. First exit node: `scripts/bootstrap-platform.py --admin-key <public key>` creates CT 100 and CT 101.
   After a node joins the site, or when `JUMP_FIREWALL` changes, run
   `scripts/bootstrap-platform.py --firewall` on the first exit node: it rewrites only the infra
   firewalls. The infra CTs leave through the site file's `management_interface`, which defaults
   to `underlay_interface`.
   Optional site file fields for this step: `infra_nameserver` (CT 100 and CT 101's resolver,
   default `1.1.1.1`) and `jump_exempt_sources` (networks many members share, such as a campus
   NAT, that the jump host's sshd never locks out).
   Each entry in `nodes` may carry an optional `mac`, the node's underlay MAC in lowercase
   `aa:bb:cc:dd:ee:ff` form. When every peer has one, the VXLAN and BGP accept rules match the
   peer's source MAC as well as its address, so a host on a shared node network cannot pass by
   forging only the address. If some peers lack a `mac`, the rules stay address only and
   `install-network.py` warns. The MAC check covers the same layer 2 segment only and does not
   stop a host that forges the MAC too; on a shared network prefer a dedicated VLAN or interface,
   or an encrypted underlay (PLAN 6.3).
   `install-network.py` also takes `evpn_asn` (default 65009) and `vrf_vxlan` (default 99999)
   for a site whose network already uses those numbers.
3. Every node: `scripts/build-templates.py` imports the prepared images (below).
4. CT 100: write `/etc/carrel/config.json` from `sites/<site>/config.example.json`, mode 0640.
   `domain` is the site's own DNS zone, where tenants get `*.<slug>.<domain>` (required, no
   default); `public_host` is the name members reach SSH ports and the jump host at (default
   `carrel.<domain>`). Both are fixed for the life of a site: names already handed out keep them.
   `site` names the site in `catalog_get` and in the comment carrel writes on each DNS record
   it owns, `carrel:<site>:tenant:<n>` or `carrel:<site>:grant:<id>`. A site with no `site`
   writes `carrel:b09:`, the tag every site wrote before tags named the site. Carrel takes only
   records with its own tag as its own. Two sites that share a zone need a different `site`
   each, or each takes the other's records for its own. Set `site` before the site publishes a
   name: a site that changes it finds its existing records foreign until their comments are
   changed to the new tag at the DNS provider.
   A config may instead list its site under `sites`, one entry with `name`, `public_address`,
   `nodes`, `fetch`, `no_gateway`, `service_hosts` and `ipv6_prefix`, in place of the flat keys
   of the same names (`site` becomes `name`). Use one form or the other. A config lists 1 site
   until each site has its own desired state and exit node (#1036).
   The DNS provider is optional. A site that sets neither `cloudflare_zone` nor
   `cloudflare_token` runs without one: members register, machines, networks and public ports
   work, and `catalog_get` shows the feature `site_names` as unavailable. Names under `domain`
   (`domain_create` with `sub`, an HTTPS publication of `deployment_apply`, a service preview, a
   `service_update` with `link` and `previews`, a request for a name in the site's zone) fail with
   `unsupported` before anything is written, and carrel logs `dns_provider_off` when it starts. A
   zone added with `zone_create` brings its own token and keeps working. Carrel then neither issues
   nor renews the certificate of its own name and writes no record for it. The operator points the
   name at `public_address` and places a certificate for it (from any certificate authority the
   members' machines trust) as
   `<certificate_dir>/live/_origin/fullchain.pem` and `privkey.pem` (default `certificate_dir`
   `/var/lib/carrel/certificates`; owner `carrel`, mode 0600 for the key). Make the directories
   as `carrel` too (`install -d -o carrel -g carrel -m 700` on each): carrel keeps the pairs it
   issues beside it, and cannot once they are root's. The next reconcile gives
   the pair to the gateway, which then serves the origin, with or without tenants (#994). To
   replace it, write the new files and run `reconcile_run`. A site that gets a provider later keeps
   the placed pair until a third of its lifetime is left: carrel then issues its own and moves the
   placed one to `<certificate_dir>/placed/` (#1492). The maintenance pass logs
   `origin_certificate_missing` while there is no pair and `origin_certificate_expiring` (with
   `days_left`) once fewer than 30 days remain, at most once a day. Setting only one of the two keys is
   a mistake: registration stays paused, as before. Decide before the first tenant registers:
   with no provider the slug of a new tenant is not checked against the records of the zone, so
   turning a provider on later can meet a slug that an existing record already uses. Do not
   turn a provider off on a site that has names under `domain`: remove those names first.
   Carrel keeps such names as they are, stops renewing their certificates and moving their
   records, adds no new one, and logs `site_names_paused` on every maintenance pass. A member
   can still remove them, and carrel then leaves their DNS records for the operator. Such a
   leftover record carries the comment `carrel:<site>:grant:<id>` of the removed grant, so a later
   grant of the same name meets it as foreign: delete the record at the provider before that
   name is granted again, or approve the new grant with `adopt`. Once a kept certificate
   expires the gateway leaves that name out and carrel logs `gateway_certificate_expired` on
   every reconcile.
   The HTTPS gateway is optional too. A site that publishes no name sets `"no_gateway": true`
   in the site file before `bootstrap-platform.py` runs and in `config.json`. CT 101 is then
   the tenant resolver alone, with no Caddy; the node forwards no port 80 or 443 to it; carrel
   sends it the hosts file only; and `domain_create`, `domain_request`, `domain_transfer`,
   `domain_update`, `zone_create`, an HTTPS publication, a service preview and `service_update` with `link` and
   previews fail with `unsupported` (feature `domains`). An SRV name is the exception (feature
   `srv_names`, #1005): it points at a public port the node forwards, so `domain_request` with
   kind `srv`, its approval and `domain_create` under the grant still work, and the start check
   does not count it. The 2 files must agree:
   `gateway-sync.py` takes the hosts alone only where it finds no Caddy, and refuses it where
   Caddy is installed, so a mismatch shows as a failed gateway sync. Carrel does not start
   with `no_gateway` while published names other than SRV names remain: remove them with
   `domain_delete` first.
   Converting a site that has a gateway to none, in order:
   1. Remove every published name except SRV names with `domain_delete`.
   2. Set `"no_gateway": true` in the site file and in `config.json`.
   3. On the node, run `pct exec 101 -- systemctl disable --now caddy` and
      `pct exec 101 -- rm /usr/local/bin/caddy`. `bootstrap-platform.py` stops and says so
      where it still finds Caddy.
   4. Run `bootstrap-platform.py`, then restart carrel. The next grant maintenance pass
      removes the address record of each grant that carrel wrote; carrel approves no domain
      request but an SRV one, and publishes no new address record. A record carrel did not write
      stays.

   Converting a site with no gateway to one, in order:
   1. Remove `no_gateway` from the site file and from `config.json`.
   2. Run `bootstrap-platform.py`. It installs the pinned Caddy in CT 101 and enables the
      unit, so HTTPS comes back after a reboot of the CT.
   3. Restart carrel. The next reconcile starts serving names, and grant maintenance
      publishes the address records again.

   With no gateway nothing serves the control plane's own name either, so such a site is
   reached through another site's control plane or on the infra network.
5. Workstation, with binaries built on the sandbox:

```sh
python3 scripts/deploy-go.py --host root@192.168.19.101 --artifacts /path/to/sandbox-built/dist
```

`deploy-go.py` copies the release to the first exit node and runs `scripts/install-control.py`
there. It creates the reader token, installs the node programs on every node, sets every node's
sshd to keys only when the site file has `"ssh_keys_only": true` (no passwords, root by key;
issue #56), and installs or
upgrades the control plane service and its backup timer. An upgrade waits for idle jobs, keeps
database, configuration, OAuth and certificates, and saves a private rollback archive; a failed
health check puts the previous binary, units and the first exit node's programs back. Nothing is compiled on the
workstation or a node. A deploy with `--artifacts` removes `/var/lib/carrel/installed.json`, the record
of the last finished release, so the next `install.sh --release` installs that release again instead
of printing `unchanged`.
Existing route/NAT state remains in place. See [rollout record 15.9](b09-rollout-record.md#159-go-control-plane-06-2026-10-02)
for the reader credential and rollback details. Secrets travel through SSH stdin and protected files.

With `"node_ssh_ca"` in the site file, root on every node also takes a lab SSH certificate whose
principal is listed there. Keys keep working beside certificates.

```json
"node_ssh_ca": {"key": "<the lab user CA public key>", "principals": ["<member>", "svc:<portal service>"]}
```

A principal is a member name, or `svc:<slug>` for everyone a portal service grants. To add or
remove someone, change `principals` in `/etc/carrel/site.json` on the first exit node, then run
`python3 configure-nodes.py` from the newest `/var/lib/carrel/go-upgrade-*` directory there, or
deploy again. Removing `node_ssh_ca` removes the CA files while `ssh_keys_only` stays on; the
node sshd step does not run without it. A certificate already issued keeps working until it
expires (at most 24 hours). A run that fails on a node puts that node's previous drop-in and CA
files back.

Deploy a published release with `deploy-go.py --host <first exit node> --release vX.Y.Z`: it
downloads the release archive, checks it against the release's `SHA256SUMS`, and installs the
binaries and scripts from the archive. `--artifacts` deploys a development build instead, and
`/healthz` then reports `"release": false`.

After a deploy, `node_list` shows the control plane's build (`control_plane`), each node's
`version` (the release its programs came from) and `stale_nodes`, the nodes whose programs came
from another release. `node_list` with `node=<name>` adds the machines on that node, largest
first, with their tenant and what holds them there. `detail=full` returns everything, such as the
inventory, agent and plugins; it is large for one node and too large for most MCP clients for all. A failed upgrade restores the programs on the first exit node
only, so the other nodes show up there until the next successful deploy.

`node_list` with `node=<name>` and `detail=full` also shows the node's `inventory.services`: the state of `pve-cluster`, `pvestatd`,
`pve-firewall`, `corosync` (on a clustered node) and `proxmox-firewall` (when enabled). A node
with any of them not `active` has `services_ok: false`, and every `node_list` names it in `degraded_nodes`. Start the
unit by hand and restart its dependents: a unit that failed on a dependency at boot stays failed.

[Back up the control plane](site/operate/back-up-the-control-plane.md) sends its data to another host each
night and restores it.

## The jump host

The jump host takes the same certificates on its own user, `ca`, so a member needs no saved key:
`ssh -J ca@carrel.winlab.tw user@<address>` (`ssh_jump_certificate` in `machine_get` with `detail=full`). `jump@` keeps
taking only keys. A separate user, because the client offers the certificate from `step ssh login`
before its keys and sshd uses the first line that matches: on `jump@` a certificate line would shut a
member out of service ports and teammates' machines that their keys open.

sshd asks the control plane at each login (#1369). `configure-nodes.py` points it at
`scripts/jump-access.py` for `jump` and `ca` (`Match User jump,ca`, `AuthorizedKeysCommandUser nobody`,
`AuthorizedKeysFile none`), and installs the script, the `ca` user and the sshd file. The helper posts
the offered key or certificate to `POST /internal/jump-access` on CT 100 and prints the lines the
control plane answers:

- A key offered to `jump`: the saved key's line, with the machines and ports it opens.
- A user certificate offered to `ca`: one line that forwards to port 22 of every machine whose
  principals file names one of the certificate's principals, so `ca@` reaches exactly the machines
  that let the certificate log in. One line, because sshd uses only the first line that matches.

sshd still checks the certificate's signature, validity period and principal itself. The helper
refuses any answer that is not a forward to a tenant machine (port 22 only for `ca`). Without
`ssh_user_ca` the control plane answers no certificate. A revoked key or grant is gone at the next
login; a connection that is already open stays.

Nothing is pushed to the jump host (#1395, #1396). It keeps no keys file and no certificate map, and
the control plane no longer logs in to CT 102. The helper keeps the last good answer for each key
for 30 minutes. A member who logged in shortly before a control plane outage keeps access for that
long; a key with no kept answer is refused until the control plane is back.

The deploy asks before it stops the control plane. `install-control.py` runs the new helper in CT 102
as `nobody` with `--check` while the old release still serves. When the control plane does not answer,
or CT 102 cannot run a command within 60 seconds, the deploy stops there and the old release keeps
serving. As its last step the deploy asks again and prints a warning when there is no answer. That is the first
check on a first install, on a restore, and for a jump host this deploy configured. To ask by hand, in
CT 102:

```sh
runuser -u nobody -- python3 /usr/local/lib/carrel/jump-access.py --check; echo $?
```

`0` means the control plane answered. `1` prints the reason: the url or token file is missing or
writable by others, or the control plane gave no usable answer.

What the jump host needs, in order, from the first exit node:

1. Run `scripts/bootstrap-platform.py --firewall` (or the site's firewall step), so CT 102's firewall has
   `OUT ACCEPT -dest 10.200.0.3 -p tcp -dport 8080` and the infra nft rules let `10.200.0.4` reach
   `10.200.0.3:8080`. Until then the helper cannot reach the control plane and every jump login is refused.
2. Run `scripts/deploy-go.py` (it ships `jump-access.py`; its install runs `configure-nodes.py` and then starts
   carrel). The run makes the shared token once in CT 100 (`/etc/carrel/jump-access-token`, `carrel` only, mode
   0600), names it as `jump_access_token_file` in `config.json`, and installs the same value in CT 102 as
   `/etc/carrel-jump/access-token` (owned by `nobody`, mode 0600, because the helper runs as `nobody`) with
   `access-url` beside it. The token is never printed.
3. In CT 102, check `sshd -T -C user=jump,host=h,addr=10.200.0.3 | grep authorizedkeys` and the same for
   `user=ca`: the command is `jump-access.py %u %t %k` and the keys file is `none`. Then log in once by key
   and once by certificate.

Upgrading from a release that pushed (0.38.0 or older). Deploy 0.35.0 or newer first and check a
login: from 0.35.0 the jump host asks at login and the pushed files are only a second source. The first
deploy of a release without the push then removes, in CT 102, `jump-sync.py`, `jump-cert.py`,
`/etc/carrel-jump/jump`, `/etc/carrel-jump/certs.json`, the generation files under
`/var/lib/carrel-jump`, and the control plane's forced-command lines in root's `authorized_keys`.
`configure-nodes.py` does this after sshd has the new file. A site bootstrapped earlier keeps
`AuthorizedKeysFile .ssh/authorized_keys /etc/carrel-jump/%u` in `carrel-jump.conf`; the `Match` block
overrides it for both users, so a line left in a keys file admits nobody.

Going back to a release that pushed:

- `install-control.py rollback` puts the older binary back and runs the older release's
  `configure-nodes.py`. That installs `jump-sync.py` and `jump-cert.py` in CT 102 again, from the copies
  the node keeps in `/usr/local/lib/carrel` (a deploy never removes them), and the older control plane
  pushes once they are there. Until then it logs `jump_sync_failed` (6 lines in the staging run), and
  logins keep working through the login-time check.
- After a failed deploy, the installer restores the older binary alone. That control plane logs
  `jump_sync_failed` and answers `jump: unavailable`, because CT 102 no longer takes its push. Logins keep
  working through the login-time check. Deploy again, or run the older stage's `configure-nodes.py`
  (`/var/lib/carrel/go-upgrade-<stamp>/configure-nodes.py`) and restart carrel.
- `bootstrap-platform.py` of this release writes `carrel-jump.conf` without the
  `AuthorizedKeysFile ... /etc/carrel-jump/%u` line. Where it has run, an older release's pushed keys
  file is not read after going back, and logins use the login-time check alone. Run the older release's
  `bootstrap-platform.py` to get the line back.
- `deploy-go.py --release` from a newer checkout still stages `jump-sync.py` and `jump-cert.py` when the
  release archive has them, so 0.38.0 and older install as before.

## The first boot of a VM

Never change the cloud-init instance id of a VM by hand: it reruns first boot and regenerates the host keys.
A VM created after #1372 has a pinned id (`carrel-<uuid4>`) in its meta snippet
`local:snippets/carrel-<vmid>-meta.json`, so changing its user-data or migrating it does not rerun
first boot. An older VM has no snippet; its id comes from the SHA-1 of its stored user-data and
network bytes, so never regenerate those files. Only `machine_access_reset` changes a pinned id, on purpose.

Test site check for the pinned id, on a new VM (the test site needs 2 nodes, PLAN 10.5):

1. Change its user-data and migrate it to another node.
2. Run `cloud-init status` and compare the SSH host keys with the ones from before: they are
   unchanged and first boot did not rerun.
3. Run `machine_access_reset`, then check again: first boot does run (`cloud-init status` shows a
   new run). The reset file keeps the host keys, so they stay the same.

## Known limits

Lost-key console recovery remains unavailable. Control backups include SQLite, configuration and
certificates, not tenant disks. Full tenant disaster restoration and install-from-scratch acceptance
remain separate release gates.

## B09

WinLab's own site. Its files are `sites/b09/cluster.json` and `sites/b09/config.example.json`.

- Guest storage: the ZFS pool `local-zfs`.
- Shared storage for CT templates, ISOs and imports (`content_storage`): the NFS storage `rs822rp1`.
- Package mirror (`apt_mirrors`): NYCU's.
- `jump_exempt_sources`: `140.113.0.0/16`, the campus NAT.
- `site`: `b09`, so DNS records carry `carrel:b09:`, the tag a site with no `site` also writes.
- OIDC groups: `winlab-admin` for admins, the `lab-member/...` groups for members, and project
  tenants under `winlab-projects/` ([Identity provider](site/operate/identity-provider.md)).
- Rollout history: [b09-rollout-record.md](b09-rollout-record.md).
