---
title: Import machines from another host
description: Move a VM or a container from an older Proxmox VE host into a tenant, with its disks, and go back if you must.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Carrel can take over a guest of another Proxmox VE host. It shuts the guest down, copies its disks, and starts it as a
machine of the tenant you choose. The old guest stays on the old host, stopped and locked, until you delete it.

## Before you begin

- The other host runs Proxmox VE, and the control plane can reach its port 8006.
- A time when the guest may be off. It is off for the whole copy.
- Room for the guest in the tenant's quota and on the node.
- The guest has no ISO in its drive, no detached disk, no `protection`, and is not under Proxmox HA. Its disks are all on
  ZFS or all on something else.

## Prepare both hosts

1. On the old host, make a token that sees only the guests to import. Here they are 120 and 121:

   ```sh
   pvesh create /pools --poolid carrel-import
   pvesh set /pools/carrel-import --vms 120,121
   pveum role add CarrelImportSource --privs "VM.Audit VM.Migrate VM.Config.Disk VM.Config.CDROM VM.Config.Cloudinit VM.PowerMgmt Pool.Audit"
   pveum user token add root@pam carrel-import --privsep 1
   pveum acl modify /pool/carrel-import --tokens 'root@pam!carrel-import' --roles CarrelImportSource
   pveum acl modify /storage --tokens 'root@pam!carrel-import' --roles PVEAuditor
   ```

   The third command shows the token's secret once.

2. On the node that will receive them, make a token too:

   ```sh
   pveum role add CarrelImportTarget --privs "Sys.Audit Sys.Incoming VM.Allocate VM.Audit VM.PowerMgmt VM.Config.Disk VM.Config.CDROM VM.Config.Cloudinit VM.Config.CPU VM.Config.Memory VM.Config.Network VM.Config.Options VM.Config.HWType Datastore.AllocateSpace Datastore.Audit SDN.Use"
   pveum user token add root@pam carrel-import --privsep 1
   pveum acl modify / --tokens 'root@pam!carrel-import' --roles CarrelImportTarget
   pvesm set local --content iso,vztmpl,backup,snippets,import,images,rootdir
   ```

   The last command lets `local` hold a disk on its way. Without it, the import fails after the guest is already off.

3. On each of the two hosts, read the fingerprint of its certificate:

   ```sh
   openssl x509 -in /etc/pve/local/pve-ssl.pem -noout -fingerprint -sha256
   ```

4. Put both secrets in container 100, each in a file of its own. `old` is the name you give the old host:

   ```sh
   pct enter 100
   install -d -o carrel -g carrel -m 700 /var/lib/carrel/sources
   install -o carrel -g carrel -m 600 /dev/stdin /var/lib/carrel/sources/old.secret
   install -o carrel -g carrel -m 600 /dev/stdin /var/lib/carrel/sources/_target.secret
   ```

   Paste each secret, then press Ctrl+D twice. The file may have no empty line at its end.

5. Add the receiving node to [`config.json`](change-the-configuration.md), check the file and restart Carrel:

   ```json
   "source_dir": "/var/lib/carrel/sources",
   "import_target_endpoint": "10.0.10.11",
   "import_target_node": "pve1",
   "import_target_token_id": "root@pam!carrel-import",
   "import_target_fingerprint": "<the fingerprint of the node>",
   "import_hop_storage": "local"
   ```

6. If the old host has a private address, let the control plane reach it. Add it to `/etc/carrel/site.json` on the first
   exit node, then run the second command in the `scripts` directory of the release:

   ```json
   "import_sources": ["192.168.20.5"]
   ```

   ```sh
   python3 bootstrap-platform.py --firewall
   ```

7. Register the old host:

   ```sh
   carrel tool source_create '{"name": "old", "api_url": "https://192.168.20.5:8006",
     "token_id": "root@pam!carrel-import", "fingerprint": "<the fingerprint of the old host>"}'
   ```

   The answer has the version of the old host.

## Import a guest

1. Look at the plan. It changes nothing:

   ```sh
   carrel tool machine_import '{"tenant": "alice", "source": "old", "guest": 120, "dry_run": true}'
   ```

   `plan.changes` lists what will be different: the address, the network card, and who can log in.

2. Import it:

   ```sh
   carrel tool machine_import '{"tenant": "alice", "source": "old", "guest": 120, "confirm": true}'
   ```

   `operation_get` follows it. A disk of 10 GB takes about 5 minutes.

To bring over a name or a public port of the guest, add `grants` to both calls:

```json
"grants": {
  "domains": [{"name": "old.example.org", "adopt": true}],
  "ports": [{"public_port": 25565}]
}
```

They then wait for the owner, who uses them with `domain_create` and `port_create`.

## Verify

`machine_get` shows the machine with `"image": "imported"` and `"state": "ready"`. It has no public port yet: open one
for SSH with `port_create` and port 22. The owner's saved keys work, and the files are there.

## Roll back

1. Delete the machine in Carrel with `machine_delete`.
2. On the old host, take the lock away and start the guest. It is as it was before the copy:

   ```sh
   qm unlock 120 && qm start 120
   ```

   For a container, use `pct`.

A VM comes back without its cloud-init disk. Make a new one if it needs it.

## When everything is over

Delete both tokens, take `import_sources` out of the site file, and run `bootstrap-platform.py --firewall` again.
Delete the old guests after a time that feels safe.

## If it fails

| What you see | Do this |
| --- | --- |
| `The source could not be reached` | The firewall is closed: step 6. Or the old host does not answer on port 8006 |
| `unknown field` from the check of `config.json` | A key has a typing error |
| The machine has the state `import_failed` | The copy stopped after the guest was off. Look for it on the node with `qm config <VMID>`. Delete the machine in Carrel, then roll back |

## Related

- [Change a machine](../use/change-a-machine.md)
- [config.json reference](../reference/config.md)
