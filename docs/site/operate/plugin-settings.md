---
title: Plugin settings
description: What each plugin reads on a node, the rights its token needs, and what an admin must know before installing it.
type: reference
audience: site admins
---

Each plugin below has a release in [zyx-tw/carrel-dist](https://github.com/zyx-tw/carrel-dist/releases).
[Install plugins](install-plugins.md) says how to list one in the site file.

## snapshot: disk snapshots

### Notes for admins

`plugins/snapshot` takes, deletes and rolls back disk snapshots through the PVE HTTP API (#663).
It has its own release, tagged `snapshot-v<version>`, whose `snapshot.tar.gz` a site file lists
with `network: true` and `env_file: true`. Until the core snapshot tools are removed, their
names win and the plugin's tools are left out.

1. Run `scripts/configure-snapshot-plugin.py` as root on every node that runs the plugin. It
   makes the token `root@pam!carrel-snapshot` with `VM.Audit`, `VM.Snapshot` and
   `VM.Snapshot.Rollback` on `/vms`, and nothing else: power stays with carrel. The secret is
   kept in `/etc/pve/priv/carrel-snapshot.json`, so every node uses one token.
2. The script writes `/etc/carrel/plugins/snapshot.env` (root's, mode 0600) with the API URL, the
   token and this node's PVE name, read from `/etc/pve/local`: it can differ from the host name.
3. It copies the cluster CA to `/etc/carrel/plugins/snapshot-ca.pem`, mode 0644. The plugin's
   dynamic user cannot read `/etc/pve/pve-root-ca.pem`. A second run keeps the token; one that
   finds the token without its secret replaces it. `--remove` takes all of it away.

The plugin saves each run under its idempotency key before it sends the request, and the task's
UPID once PVE answers. A plugin that restarts follows the same task; one whose answer was lost
finds the task by its type and start time, and sends the request again only when PVE has none.
A snapshot name has at least 2 characters: PVE refuses a one-character name.

#### Going back to a release before the snapshot plugin

Releases before v0.18.0 kept snapshots in core rows, and v0.18.0 to v0.81.1 moved them into the
plugin ledger at start. Later releases do neither: they do not start on a database that still has
core snapshot rows (start v0.81.1 once first), and a rollback goes back no further than v0.18.0.

## backup: scheduled backups

### Install

1. Run `scripts/configure-backup-plugin.py --backup-storage <storage> --guest-storage <storage>`
   as root on every node that runs the plugin. It makes the token `root@pam!carrel-backup`, writes
   `/etc/carrel/plugins/backup.env` and copies the cluster CA to
   `/etc/carrel/plugins/backup-ca.pem`.
2. List the release's `backup.tar.gz` in the site file with `network: true` and
   `env_file: true`.

The environment holds:

| Variable | Meaning |
|---|---|
| `CARREL_PVE_URL` | `https://localhost:8006` unless set |
| `CARREL_PVE_TOKEN` | `PVEAPIToken=<user>!<token>=<secret>` |
| `CARREL_PVE_NODE` | this node's PVE name |
| `CARREL_PVE_CA` | `/etc/carrel/plugins/backup-ca.pem` unless set |
| `CARREL_BACKUP_STORAGE` | the backup storage; without one, Probe says the site has none |
| `CARREL_GUEST_STORAGE` | the guest storage a restore puts the disks on |
| `CARREL_SITE` | the site file's `site` |

The token needs `VM.Audit` and `VM.Backup` on `/vms`;
`Datastore.Audit`, `Datastore.AllocateSpace` and `Datastore.Allocate` on the backup storage;
`Datastore.AllocateSpace` on the guest storage; and `SDN.Use` on
`/sdn/zones/tenants` and `/sdn/zones/private`.

### Notes for admins

- Each backup's note is `carrel-backup <site> <allocation id> <run key>`. Never remove such a
  backup by hand while its machine has a schedule; `backup_disable` removes them all.
- Nothing sweeps backups whose schedule record is gone (after `plugin_record_delete`, or a
  restore of an older control plane). List the backup storage, find notes whose allocation id no
  machine has (`machine_get` with `detail=full` shows `allocation_id`), and remove those by hand.
- The plugin removes the state file of a finished run after 30 days, once a day.
- The plugin does not wait for a Proxmox Backup Server's verification. A backup that failed it is
  removed at the next run, and the 7 newest of the others stay.
- A machine with a schedule cannot be deleted, frozen, moved or given a larger disk until its owner
  runs `backup_disable`. A restore is refused while the machine has snapshots.
- A removal Proxmox refuses with 400, 401 or 403 fails the run at once; fix the token, then run
  `backup_disable` again.
- The token no longer holds `Sys.Audit` on the node. After you upgrade the plugin on every node,
  run the configure script once on any node; it removes the old `/nodes` ACLs and the
  `CarrelBackupNode` role. An older plugin still asks for `Sys.Audit` in its Probe, so upgrade it
  first.

## freeze: park stopped machines

### Settings

The plugin reads its own environment, never the control plane config:

| Variable | Meaning |
|---|---|
| `CARREL_PVE_URL` | `https://localhost:8006` unless set |
| `CARREL_PVE_TOKEN` | `PVEAPIToken=<user>!<token>=<secret>` |
| `CARREL_PVE_NODE` | the PVE node name |
| `CARREL_PVE_CA` | `/etc/carrel/plugins/freeze-ca.pem` unless set |
| `CARREL_BACKUP_STORAGE` | the backup storage to freeze to |
| `CARREL_GUEST_STORAGE` | the site's guest storage (the node agent's `storage`), where a thaw restores the disks |
| `CARREL_TENANT_POOL` | the PVE pool a thaw restores the machine into; `configure-freeze-plugin.py` creates `carrel-tenants` and writes it. Unset, a restore names no pool. PVE checks `VM.Allocate` on `/vms/<vmid>` or `/pool/<pool>` for it |
| `CARREL_SITE` | this carrel site's name, the site file's `site` (such as `b09`); every backup note names it |
| `CARREL_FREEZE_VERIFY_WAIT` | seconds to wait for a backup's verification on a Proxmox Backup Server, 0 to 3600, `1800` unless set |

Probe says unsupported when the node does not have the backup storage, when the storage is disabled
or does not hold the content type `backup`, or when it is local to each node on a cluster of more
than one node (a thaw runs on any node, and would not find the backup). It also asks the node to
list the backups on the storage and says unsupported when that takes more than 3 seconds: a freeze
reads that list as it goes, inside the 5 seconds a plugin has to answer. PVE checks a storage before
it lists it, and on NFS that check waits 10 seconds when the node cannot reach port 111 of the
server. When the plugin is supported, its `reason` says which of the 2 a freeze does here: wait for
the verification, or go on with none.
Probe also says unsupported when no backup storage, guest storage or site is set, or when the token lacks `VM.Audit`,
`VM.Backup`, `VM.Allocate` and `VM.Config.Options` on `/vms`, `Datastore.Audit`,
`Datastore.AllocateSpace` and `Datastore.Allocate` on the storage, `Datastore.AllocateSpace` on the
guest storage, `Sys.Audit` on `/nodes/<node>`, or `SDN.Use` on `/sdn/zones/tenants` and
`/sdn/zones/private`. `VM.Config.Options` clears the machine's `onboot` before the backup; `Sys.Audit`
lets the plugin see starts of the machine by any user, which prove it unchanged before removal;
`SDN.Use` lets a restore put the NICs back on their networks, which PVE checks for any user but
`root@pam`.

On a Proxmox Backup Server storage, the account PVE signs in to the PBS with must also be able to remove a
backup: `Datastore.Prune` (for example the role `DatastorePowerUser`) on the datastore, besides
`DatastoreBackup`. PVE removes a backup in a task, and without that privilege the task fails; the plugin
follows it, reports the backup as kept, puts its protection back, and the backup stays on the storage. PBS
also checks that the account owns the backup group, so after the account changes, `DatastorePowerUser`
alone may not be enough.

### Notes for admins

- The backup storage may be any PVE storage that holds backups. On a cluster of more than one node
  it must be shared, or Probe says unsupported. `node_list` with `node=<name>` and `detail=full` shows under `agent.plugins` which
  of the 2 a freeze does there: wait for the verification, or go on with none.
- Each node must list the storage's backups within 3 seconds, or Probe says unsupported there. A
  node that logs `pvestatd: status update time (10.9 seconds)` checks a storage slowly: on NFS, let
  the node reach TCP port 111 of the server, or have the server reject the port.
  A thaw lists the backup again when it starts, within the 5 seconds the agent gives one plugin
  call, so a node with a slow storage cannot start a thaw either.
- On a Proxmox Backup Server, the account PVE signs in to the PBS with needs `Datastore.Prune` on
  the datastore (for example the role `DatastorePowerUser`), besides `DatastoreBackup`. Without it
  PVE's removal task fails: the plugin reports the backup as kept and protects it again, so thawed
  and deleted machines leave their backups behind. Probe checks the PVE token only, not this
  account.
- After the backup storage changes, a node lists the old one as a former storage, so a machine
  frozen there still thaws from it. Nothing sweeps a former storage: once no frozen machine names
  it, remove its leftover `carrel-freeze` backups by hand, then run
  `configure-freeze-plugin.py --forget-backup-storage` on every node that lists it.
- Upgrade carrel and the plugin together. A plugin from this release answers `verification: none`
  on a storage that is no Proxmox Backup Server, and an older carrel marks such a frozen machine
  `backup_unexpected`. A deploy that stopped half way can leave an older plugin on some nodes: a thaw
  placed there refuses a backup that only the newer plugin reads, and its retry stays on that node.
  Finish the deploy on every node, then run `operation_retry`.
- `backup_storage` and `freeze_verify_wait` in `config.json` are read and ignored from this release
  on; `freeze_release` and `frozen_total_gb` stay.
- A thaw runs on the node carrel places the machine on, so every node needs the plugin.

At its first start this release moves every core frozen row into a record (`frozen_migration` in
the log). It refuses to start, changing nothing, while a freeze, a thaw or a delete of a frozen
machine still runs, while a thaw is begun, or when a row names no carrel backup or still has a
machine row: finish those with the older release first.

#### What a freeze does with the backup storage

Admins set this up by hand; carrel does not manage the backup storage. Any PVE storage that holds
backups works. With a Proxmox Backup Server, add the datastore to Proxmox VE as a PBS storage (use a
namespace of its own for frozen machines) and turn on **Verify New Snapshots** for the datastore: a
machine is removed only after PBS reports its backup verified, so without it every freeze fails and the
machine stays. A storage of any other type (a directory, NFS) verifies no backup: there the machine is
removed once the backup task ended well and the backup is on the storage with a size, so nothing has
read the backup back. On a cluster of more than one node the storage must be shared, since a thaw runs
on any node. The environment of the plugin names the storage and the wait for the
verification. `/etc/carrel/config.json` keeps two settings:

```json
{ "freeze_release": ["public_ips", "special_ports", "special_domains"], "frozen_total_gb": 100 }
```

`freeze_release` is optional and lists what a machine must have released first (these three by default).
`frozen_total_gb` caps the frozen disk space across every tenant. carrel marks each backup protected once
PBS has verified it, so PBS prune jobs skip it from then on; still keep prune jobs off the frozen
namespace, and never delete its backups by hand: `machine_delete` and `machine_thaw` remove them.
The PBS account that PVE signs in with needs `Datastore.Prune` on the datastore (for example the role
`DatastorePowerUser`) as well, or the removal fails and the backup is kept.

The cluster may also run scheduled backups of the same machines, into this storage or another. carrel
tells its own backups apart by their notes (`carrel-freeze <site> <run>`) and never reads, reuses, counts or
removes any other: scheduled backups of a frozen machine stay as they are, outside `frozen_gb`, and
follow the retention of their job. A freeze always takes a backup of its own of the stopped machine. The
plugin turns off start-at-boot before the backup and checks again, once PBS has verified it, that the
machine has not been started or changed since (any start PVE logs counts); a machine that ran in between
keeps running and the backup is removed. A freeze whose plugin could not be asked how it went is retried
under the same run, so the retry finds the backup it made. If the removal of the machine fails after the
backup, the backup is kept as the only whole copy, the machine names it, and an admin decides. Power,
resize and delete requests for the machine wait while a freeze or a thaw runs.

A freeze or a thaw copies for minutes to hours without holding carrel's writer lock, so other tenants'
requests go on. A thaw that is cut off is finished by retrying it (`operation_retry`), on the node where it
began; `machine_delete` of that machine discards the half-restored one first.
While no node reports the freeze plugin as supported, `machine_freeze` fails with `unsupported` and `catalog_get` lists `machine_freeze` under the site's `features.unavailable` with the plugin's reason, such as a missing storage or a token privilege.

#### Going back to a release before the freeze plugin

Releases before v0.22.0 kept frozen machines in core rows, and v0.22.0 to v0.81.1 moved them into
the plugin's records at start. Later releases do neither: they do not start on a database that still
has core frozen rows (start v0.81.1 once first), and a rollback goes back no further than v0.22.0.

## hpc: jobs on a GPU cluster

### Settings

The plugin reads `/etc/carrel/plugins/hpc.env` (site file entry with `network: true` and
`env_file: true`; root's, mode 0600).

| Variable | Meaning |
|---|---|
| `HPC_ADDR`, `HPC_USER`, `HPC_PASSWORD` | The login node (`host:22`) and the cluster account |
| `HPC_HOST_KEY` | The login node's key, as one `authorized_keys` line |
| `HPC_JUMP` | `user@host:port` of a jump host, when the cluster does not allow this node's address |
| `HPC_JUMP_KEY` | The jump host's private key, base64 |
| `HPC_JUMP_HOST_KEY` | The jump host's key, as one `authorized_keys` line |
| `HPC_QUEUES` | `type:partition:max_minutes:max_gpus[:gres[:cpus_per_gpu:mem_gb_per_gpu]]`, comma separated, in order of preference |
| `HPC_STATUS_URL` | The cluster's status service, read with curl from the login node (`GET /queue`, `/nodes`), such as `http://status.example.org:8050`. Without it `hpc_cluster` shows limits only, as Slurm hides other members' jobs |
| `HPC_CPUS_PER_GPU`, `HPC_MEM_GB_PER_GPU` | What a job asks for per GPU; 8 and 64. Slurm may otherwise ask for the whole node's memory, and a queue limit keeps the job waiting for ever |
| `HPC_ROOT` | Directory under the account's home the plugin writes in; default `carrel` |
| `HPC_PRELUDE` | Shell run first; default loads the `slurm` module |
| `HPC_TIME_ZONE` | IANA zone the month starts in, such as `Asia/Taipei` |
| `HPC_GPU_HOURS`, `HPC_SCRATCH_GB` | Default limits; 10 and 50 |
| `AWS_ENDPOINT_URL`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION` | The S3 service of the scratch areas, path-style |
| `GITHUB_TOKEN_<ACCOUNT>` | A member's GitHub token for private code: the account in upper case with `-` as `_`; an account that is not plain adds `_` and a hash (`TokenKey`) |
| `HPC_FAKE=1` | A stand-in cluster on the node, for a test site |

The NYCU HPC wants the GPU type named: `HPC_QUEUES=h100:trialq:30:1:gpu,...` makes
`--gres=gpu:gpu:1`.

#### Jump host

The cluster allows a few addresses per account. When the node's address is not one of them, go
through a host that is. Give the plugin its own key there, limited to the login node's port:

```text
restrict,port-forwarding,permitopen="login.example.org:22" ssh-ed25519 AAAA... carrel-hpc-jump
```

Make the account's shell `/usr/sbin/nologin`.

### Security

- The S3 key and the GitHub tokens stay in the plugin. The cluster gets file contents over SSH,
  and the member gets presigned URLs.
- The script of each call goes on stdin, not the command line, so other users of the login node do
  not see it in `ps`.
- On a shared cluster account, every member's job runs as the same user and can read the others'
  files under `HPC_ROOT`. A member's tools act only on jobs of their own machine.

### Limits

- A job's state lives on the node of its machine, so a machine with a running job cannot freeze or
  migrate.
- A member with no carrel machine cannot use it: every operation names a machine.
- Each node's plugin keeps its own state. A bucket names the area that owns it in `.carrel/owner`,
  so a member's tools work from any of their machines. A new area takes the bucket over, files and all;
  the old one stops counting it, and deleting it leaves the files.
- A private repository needs a token an admin puts in the settings.
