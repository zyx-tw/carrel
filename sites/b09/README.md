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
