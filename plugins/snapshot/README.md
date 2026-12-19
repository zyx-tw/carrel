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

Releases before v0.18.0 kept snapshots in core rows, and v0.18.0 to v0.81.1 moved them into the
plugin ledger at start. Later releases do neither: they do not start on a database that still has
core snapshot rows (start v0.81.1 once first), and a rollback goes back no further than v0.18.0.

