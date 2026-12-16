# B09

WinLab's own site. Its files are [cluster.json](cluster.json) and [config.example.json](config.example.json).

- Guest storage: the ZFS pool `local-zfs`.
- Shared storage for CT templates, ISOs and imports (`content_storage`): the NFS storage `rs822rp1`.
- Package mirror (`apt_mirrors`): NYCU's.
- `jump_exempt_sources`: `140.113.0.0/16`, the campus NAT.
- `site`: `b09`, so DNS records carry `carrel:b09:`, the tag a site with no `site` also writes.
- OIDC groups: `winlab-admin` for admins, the `lab-member/...` groups for members, and project
  tenants under `winlab-projects/` ([Identity provider](../../docs/site/operate/identity-provider.md)).
- Rollout history: [b09-rollout-record.md](../../docs/b09-rollout-record.md).

## The live file

B09 runs on `/etc/carrel/site.json` on `carrel01`, not on this copy. To change B09, edit the live file and then
bring this copy in line. Do not copy this one over it: the two differ on purpose or until the next change.

Compared on 2026-12-17:

| Key | This copy | The live file | Why |
| --- | --- | --- | --- |
| `node_ssh_ca.principals` | 1 name | 1 more name | This repository is public, so it does not say who else has root |
| `jump_exempt_sources` | The campus NAT | Not there | The jump host runs with it. A `bootstrap-platform.py` run with the live file would drop it |
| `backup_target` | The backup host | Not there | A hand-written entry in the control plane's `ssh_config` names the same host and port |
| `plugins`, the `url` of `freeze` | `zyx-tw/carrel` | `NYCU-WinLab/carrel` | The repository moved. The old address redirects to the same file, with the same `sha256` |
