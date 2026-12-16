---
title: Turn a feature on
description: What a minimal install leaves off, the setting for each feature, and how to apply it.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

A minimal install runs the core alone. This page lists every optional feature and how to switch one on.

## Before you begin

- A root shell on the first exit node.
- For a change to the site file: a workstation with `git`, `python3` and root SSH to that node, and a
  checkout of the repository. `deploy-go.py` runs there.

## Features

| Feature | Setting | It needs |
| --- | --- | --- |
| DNS provider and ACME | `cloudflare_zone` and `cloudflare_token` in `config.json` | The zone that holds `domain`, and a token that edits its DNS |
| [SSH jump host](jump-host.md) | `ssh_jump` in both files | Nothing |
| Public entry | `public` in the site file, `public_address` in `config.json` | A public IPv4 address with its gateway and VLAN |
| Client VPN | On with the public entry | UDP ports 31001 to 31254 open to the public address |
| IPv6 | `ipv6` in the site file, `ipv6_prefix` in `config.json`, the same prefix | A routed prefix (/32 to /52), and a WireGuard peer that routes it |
| [Freeze](install-plugins.md), snapshots and backups | `plugins` in the site file | For freeze and backups, a Proxmox VE storage that holds backups |
| [Image import](image-import.md) | `fetch` in both files | Nothing |
| [Services](install-a-service-host.md) | `service_host` in the site file, `service_hosts` in `config.json`. One command sets both | Nested virtualization on the first exit node |
| [Service keys](service-keys.md), for environments and webhooks | `service_env_key` in `config.json` | Nothing |
| [Control plane backup host](back-up-the-control-plane.md) | `backup_target` in the site file | A host outside the cluster that takes SSH |
| [Agent certificates](connect-nodes.md#use-certificates-in-place-of-tokens) | `agent_identity` in the site file | A step-ca with a JWK provisioner |
| [NetBox](netbox.md) | `netbox` in `config.json`, with `"enabled": true` | NetBox 4.5 or later |
| [Telemetry](telemetry.md) | `telemetry_url` in `config.json` | An OTLP/HTTP collector |
| [Lab SSH user CA](ssh-access.md#accept-certificates) | `ssh_user_ca` in `config.json` | A CA that signs your members' keys |
| [Portal keys](ssh-access.md#fetch-keys-from-your-portal) | `portal_keys_url` and `portal_keys_token_file` in `config.json` | A portal that serves members' SSH keys |
| [Alumni schedule](identity-provider.md#stop-the-machines-of-people-who-left) | `keycloak_url` and its 3 keys in `config.json` | A Keycloak client with the role `view-users` |

## Steps

1. For a setting in `config.json`, follow [Change the configuration](change-the-configuration.md).

2. For a setting in the site file, keep a copy and edit the file on the first exit node:

   ```sh
   cp -p /etc/carrel/site.json /etc/carrel/site.json.before
   vi /etc/carrel/site.json
   ```

   Then apply it from your workstation:

   ```sh
   python3 scripts/deploy-go.py --host root@pve1 --release {{version}}
   ```

   Use the release that the site runs. `install.sh` does not apply a change to a healthy host.

## Verify

> What does this Carrel site offer? Show the full catalog.

`catalog_get` with `"detail": "full"` shows every feature with `"available": true`, or the reason why it is off.

## Roll back

Put the copy back, and apply it as in step 2:

```sh
cp -p /etc/carrel/site.json.before /etc/carrel/site.json
```

## If it fails

| What you see | Do this |
| --- | --- |
| `infra.nft differs from what this release renders` | On the first exit node, run `bootstrap-platform.py --firewall` from the release's `scripts` directory. Then deploy again |
| `unchanged` and the feature is still off | Use `--host` from a workstation, not `--local` |

## Related

- [Change the configuration](change-the-configuration.md)
- [config.json reference](../reference/config.md)
