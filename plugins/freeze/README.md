# freeze

The carrel plugin for parking machines (#664): carrel's `machine_freeze` and `machine_thaw` run its `freeze` and `thaw` operations through the
Proxmox VE HTTP API. A frozen machine is a record of the `frozen` object kind; it charges
`frozen_gb` and keeps the machine's name, address, domains and ports.

`freeze` runs: the plugin takes a stop-mode backup of the stopped machine to the backup
storage (`vzdump`, which also protects the backup), waits for the backup server to verify it, then removes the machine
from the node. A failed, unverified or cancelled backup is removed and the machine stays.
Only a Proxmox Backup Server verifies a backup. The cluster's storage configuration gives the storage's type
before the backup starts, and the run keeps it: on any other type (a directory, NFS) the plugin does
not wait, and goes on once the backup task ended well and the backup is on the storage with a size
(#992). The type decides, never a backup that lacks a verification state: on a Proxmox Backup Server
such a backup is one that is not verified yet. The result's `backup.verification` is `ok` or `none`. If the
removal itself fails the backup is kept, since a half removed machine leaves it the only whole copy.
The PVE task's UPID is stored under the idempotency key in `$STATE_DIRECTORY`, so a restarted plugin
finds the task again. The core checks the site's release list (public IPs, special ports and
domains) before it calls the plugin; the plugin refuses a running machine and one with snapshots.
carrel does not route to the plugin until the last sub-issue of #664.

`thaw` restores the backup under the old VMID (`qmrestore` or `vzrestore`, every disk to the
site's guest storage, as the node agent does), checks that the guest is there, unlocked and named as the frozen record
says, and returns. It never removes the backup: until carrel has committed the live row the backup is the only copy. carrel sends the frozen record's facts as the machine:
`vmid`, `kind`, `name`, `backup_volid`, `backup_storage` and `backup_note`. A restore that fails
keeps the backup, and a half it left locked is removed. PVE destroys a locked guest only with
`skiplock`, which only `root@pam` may set and never an API token: when it refuses, the thaw fails
with the backup kept and says so, and an admin on the node removes the half with
`qm unlock <vmid> && qm destroy <vmid> --purge` (`pct` for a container) and asks again. Unlocking
alone is not enough: an unlocked half looks like the machine or like another guest. A thaw that
finds a guest with the machine's name while the backup is still on the storage, and did not restore
it in its own run, refuses and keeps the backup; an admin removes the guest as above if it is a
half, or removes the backup with `frozen-delete` if it is the machine. The result always carries
`thaw_backup` (`volid`, `note`) and `backup_removed` is false; carrel removes the backup afterwards
with `frozen-delete`. A thaw asked again with the same key returns the saved result and changes nothing.

Two operations are for admins only. `frozen-delete` removes a frozen machine's backup (`volid`, and
`note` to match the record), and with `vmid`, `kind` and `name` first removes a cut-off restore of
that machine. `backup-sweep` lists the freeze backups no record names (`keep` notes, `keep_keys`
run keys, `keep_volids`) and, only when `older_than` is given, removes the listed ones older than
that many seconds. PVE removes a backup in a task, which the plugin follows across calls and never
waits for inside one: `frozen-delete` stays running until the task ends, and the sweep lists a removal
whose task still runs under `pending`. A freeze note names the site (`carrel-freeze <site> <key>`), as the node agent's
did since #202: the sweep, and `frozen-delete` without a `note`, touch only this site's backups on
the site's backup storage, so another site may freeze into the same datastore.

## Settings and admin notes

They are on the documentation page [Plugin settings](../../docs/site/operate/plugin-settings.md#freeze-park-stopped-machines), which site admins read on carrel.zyx.tw/docs.

## Build

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=1.0.0" -o plugin ./plugins/freeze/cmd/freeze
tar -czf freeze.tar.gz plugin
```

## Test

```sh
go test -race ./plugins/freeze/
```
