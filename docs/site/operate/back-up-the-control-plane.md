---
title: Back up the control plane
description: Send a copy of Carrel's database, settings and certificates to another host each night, and restore one.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Each night, Carrel sends one archive to a host that you choose. With it, you can bring the control plane back on
a new container. It does not hold the disks of machines: use [the backup plugin](install-plugins.md) for those.

## Before you begin

- A host outside the cluster, with Python 3 and SSH for root, that the first exit node can reach.
- A workstation that can [apply the site file](turn-a-feature-on.md).

> [!WARNING]
> The archive holds private keys and tokens. Only admins of the site may have access to that host.

## Steps

1. On the backup host, install `backup-target.py` from the `scripts` directory of the release:

   ```sh
   install -D -m 0755 backup-target.py /usr/local/lib/carrel/backup-target.py
   ```

2. On the first exit node, print the key that Carrel uses:

   ```sh
   pct exec 100 -- cat /etc/carrel/service_key.pub
   ```

   On the backup host, add it to `/root/.ssh/authorized_keys`, on one line with this in front. The key can then
   run that one program, and nothing else:

   ```text
   restrict,command="/usr/local/lib/carrel/backup-target.py" ssh-ed25519 AAAA...
   ```

3. Add the host to `/etc/carrel/site.json`. `host_key` is the first two words of its
   `/etc/ssh/ssh_host_ed25519_key.pub`:

   ```json
   "backup_target": {"address": "192.0.2.9", "port": 22, "host_key": "ssh-ed25519 AAAA..."}
   ```

4. [Apply the site file](turn-a-feature-on.md#steps). When the host has a private address, the deploy ends with
   `infra.nft differs`: run `bootstrap-platform.py --firewall` on the first exit node.

## Verify

Make a backup now:

```sh
pct exec 100 -- systemctl start carrel-backup.service
pct exec 100 -- journalctl -u carrel-backup -n 5 -o cat
```

The log has `backup_complete` with the name of the file. The host keeps the newest 14 in
`/var/lib/carrel-backups`.

## Restore

> [!CAUTION]
> Everything that members did after the archive is lost: new machines, names, keys and approvals. A site with
> private sites needs [more steps](../../operator-handbook.md#restore-a-site-that-has-private-sites). Read them
> first.

1. If container 100 is gone, make a new one with `bootstrap-platform.py --admin-key admin.pub`. If it still runs,
   stop Carrel and keep a copy of what it has:

   ```sh
   pct exec 100 -- systemctl stop carrel carrel-backup.timer carrel-backup.service
   pct exec 100 -- cp -a /var/lib/carrel /root/carrel-old
   ```

2. Copy the archive to the first exit node as `/root/control.tar.gz`. Then put it into the container:

   ```sh
   pct push 100 /root/control.tar.gz /root/control.tar.gz
   pct enter 100
   ```

3. In the container, put the files back:

   ```sh
   id carrel || useradd --system --home-dir /var/lib/carrel --shell /usr/sbin/nologin carrel
   mkdir -m 700 /root/restore && cd /root/restore && tar xzf /root/control.tar.gz
   mkdir -p /var/lib/carrel /etc/carrel
   rm -f /var/lib/carrel/carrel.db /var/lib/carrel/carrel.db-wal /var/lib/carrel/carrel.db-shm
   cp carrel.db /var/lib/carrel/
   cp -a etc/carrel/. /etc/carrel/
   for d in certificates zones sources; do [ ! -d $d ] || cp -a $d /var/lib/carrel/; done
   [ ! -d files ] || cp -a files/. /
   touch /var/lib/carrel/restore-in-progress
   chown -R carrel:carrel /var/lib/carrel
   exit
   ```

4. From your workstation, install the release that made the archive, or a newer one:

   ```sh
   python3 scripts/deploy-go.py --host root@pve1 --release {{version}}
   ```

5. Look for machines that Carrel does not know any more. They were made after the archive: `qm list` and `pct list`
   show a guest that `machine_list` does not. Let the owner save the data, then remove the guest. Also copy each
   backup with the note `carrel-freeze` that no frozen machine names.

6. Let Carrel clean up and start its normal work:

   > Run reconcile_run with restore_done true on Carrel.

7. When everything works, delete `/root/restore`, `/root/control.tar.gz` and `/root/carrel-old` in the container,
   and the archive on the node.

While Carrel is down, machines, names, ports and their traffic keep working. Nobody can change anything, and
only people who used the jump host in the last
30 minutes can use it again.

## Roll back

To stop the backups, take `backup_target` out of the site file and apply it. The archives stay on the host. Each
night then logs `backup_failed`.

To undo a restore, stop Carrel, put `/root/carrel-old` back as `/var/lib/carrel`, and start it.

## If it fails

| What you see | Do this |
| --- | --- |
| `backup_failed` in the log | Try the connection: `pct exec 100 -- runuser -u carrel -- ssh -F /etc/carrel/ssh_config carrel-backup true </dev/null`. When it works, it prints `"ok": false` and `Expecting value`, because it sent no archive |
| `Permission denied (publickey)` from that | The line in `authorized_keys` is missing or broken. Do step 2 again |
| The connection hangs | Run `bootstrap-platform.py --firewall` on the first exit node |
| `site_marks_offsite_failed` every hour, with `unknown operation` | The host has an old `backup-target.py`. Install it again |
| `missing_nodes` in the result | These nodes did not answer, so the archive lacks their 3 files. The rest is complete |

## Related

- [Upgrade and roll back](upgrade.md)
- [Install plugins](install-plugins.md)
