# backup

The carrel plugin for scheduled backups of running machines (#572): `backup_enable`,
`backup_disable`, `backup_run`, `backup_restore` and `backup_list`, through the Proxmox VE HTTP API.

A member turns a machine's daily backup on with `backup_enable`. carrel keeps a `schedule`
record for the machine and charges the tenant's `backups_gb` quota 7 times the machine's
`disk_gb`. Each `backup_run` writes a snapshot-mode backup to the site's backup storage while the
machine keeps running, then keeps the machine's newest 7 backups. A backup that failed a Proxmox
Backup Server's verification counts for nothing and is removed. `backup_restore` restores one
over the stopped machine, refused when the machine's CPU, memory, disks or NICs changed since
that backup. `backup_disable` removes every backup of the machine. A machine with a schedule
cannot be deleted, frozen, moved or given a larger disk, and a restore is refused while the machine has snapshots.

Every backup carries the note `carrel-backup <site> <allocation id> <run key>`. The allocation id
is carrel's id of the machine, so a VMID used again later never shows the first machine's backups.
The freeze plugin's sweep reads only `carrel-freeze` notes.

## Settings and admin notes

They are on the documentation page [Plugin settings](../../docs/site/operate/plugin-settings.md#backup-scheduled-backups), which site admins read on carrel.zyx.tw/docs.

## Build

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=1.0.0" -o plugin ./plugins/backup/cmd/plugin
tar -czf backup.tar.gz plugin
```

## Test

```sh
go test -race ./plugins/backup/
```

The tests run the plugin against a fake PVE API over TLS.
