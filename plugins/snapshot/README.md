# snapshot

The carrel plugin for disk snapshots (#663): `snapshot_create`, `snapshot_delete`,
`snapshot_rollback` and `snapshot_list`, through the Proxmox VE HTTP API.

carrel keeps the record of each snapshot, charges the tenant's `snapshots` and `snapshot_gb`
quota and stops the guest around a rollback. The plugin starts the PVE task and follows it. It
keeps each run in `$STATE_DIRECTORY` with the task's UPID, so a restart finds the task again.

## Install

See [Install plugins](../../docs/site/operate/install-plugins.md):
run `scripts/configure-snapshot-plugin.py` on each node, then list the release's
`snapshot.tar.gz` in the site file with `network: true` and `env_file: true`.

## Build

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=1.0.0" -o plugin ./plugins/snapshot/cmd/plugin
tar -czf snapshot.tar.gz plugin
```

## Test

```sh
go test -race ./plugins/snapshot/
```

The tests run the plugin against a fake PVE API over TLS.

## Notes for admins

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

### Going back to a release before the snapshot plugin

1. Stop carrel first (`systemctl stop carrel`). `carrel -move-snapshots-back` refuses unless
   `carrel.service` is inactive or failed, and while another carrel process holds the store's
   lock file (`<database>.lock`).
2. Run `runuser -u carrel -- carrel -move-snapshots-back` with the newer binary: as the service's
   user, so the lock file and the database stay the service's. It moves the plugin's snapshot records
   back to core rows, so the older release charges each snapshot once. It also removes the
   plugin's tool and quota site rows, so the older release does not treat `snapshots` and
   `snapshot_gb` as plugin dimensions or route snapshot calls to plugin tools. It refuses, changing
   nothing, while a snapshot operation runs or a record is not ready.
3. Start the older release.

A deploy (`scripts/deploy-go.py`) restores the previous binaries when the new version fails its
health check, but it does not run the move back. A failed deploy after the forward move committed starts
the older release with the records still in the plugin ledger, which is how a collision below
happens. After such a rollback, stop carrel and run the move back with the newer binary as above.

If the older release took a snapshot under a name the plugin ledger already holds, it recorded
the existing PVE snapshot as `ready` again, without taking a new one: PVE keeps one snapshot per VM
and name. When the core row and the record agree on configuration and size, both moves merge them
and name the core row they gave up: the move back under `replaced`, the forward move under
`dropped` in the `snapshot_migration` log.

When they differ, a member deleted that snapshot on the older release and took a new one under
other resources, and only PVE can tell which row is right. Both moves then stop with `has a core
row and a plugin record that differ` and change nothing. Compare the 2 rows with
`qm config <vmid> --snapshot <name>`, then, with carrel stopped and the store backed up, delete the
wrong one (`snapshots/<vmid>-<name>` or `plugin_objects/snapshot/snapshot/<vmid>/<name>` in
`objects`) and run the move again. Do not touch PVE, or the tenant loses that snapshot.
