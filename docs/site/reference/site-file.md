---
title: The site file
description: Every key of cluster.json, the file that describes a site's nodes and network.
type: reference
audience: site admins
---

The site file says which nodes a site has, and how they connect. You write it as `cluster.json` and give it to
`install.sh --site`. Each node keeps it as `/etc/carrel/site.json`.

```json
{
  "site": "lab",
  "storage": "local-lvm",
  "underlay_interface": "vmbr0",
  "nodes": [{"name": "pve1", "address": "10.0.10.11"}],
  "exit_nodes": ["pve1"],
  "public": {"address": "192.0.2.10/24", "gateway": "192.0.2.1", "vlan": 100}
}
```

[Turn a feature on](../operate/turn-a-feature-on.md) says how to apply a change. In the tables, the last column
names the script to run again when that alone is not enough.

## The site

| Key | What it is |
| --- | --- |
| `site` | Required. A short name, one DNS label. The same as `site` in `config.json` |
| `nodes` | Required. Each Proxmox VE node: `name` is what `hostname -s` prints, `address` is its IPv4 address on the underlay |
| `nodes[].mac` | The node's MAC address on the underlay, such as `aa:bb:cc:dd:ee:ff`. With one for every node, the firewall also checks it on traffic between nodes |
| `exit_nodes` | Required. The nodes that send the traffic of machines out. The first one holds the control plane |
| `storage` | The Proxmox VE storage for disks, the same ID on every node: a ZFS pool or an LVM thin pool |
| `content_storage` | Where templates (`vztmpl`), ISOs (`iso`) and imports (`import`) go. Each is `local` unless you name another. `backup` and `frozen` name where the backup and freeze plugins keep their copies, so their setup scripts need no flags |
| `private` | `true` on a [private site](../install/private-site.md) |

## The network

| Key | What it is | Run again |
| --- | --- | --- |
| `underlay_interface` | Required. The bridge that carries the network between nodes | `install-network.py` |
| `tenant_interface` | Another device for the network of machines between nodes, such as a faster switch | `install-network.py` on every node, then `bootstrap-platform.py --firewall` |
| `nodes[].tenant_address` | The node's address on `tenant_interface`. Then every node needs one, and none may have `mac` | The same |
| `uplink_interface` | The device that leads out, when it is not the one of the default route | `install-network.py` |
| `management_interface` | The device that the platform's containers use to go out. `underlay_interface` unless you name another | `bootstrap-platform.py --firewall` |
| `infra_nameserver` | The DNS server of the platform's containers. `1.1.1.1` unless you name another | `bootstrap-platform.py` |
| `protected_addresses` | More networks that machines must not reach, such as `["198.51.100.0/24"]` | `install-network.py` |
| `public_entries` | Single ports on protected public addresses that machines may reach, as `{"address": "198.51.100.7/32", "port": 443}` | `install-network.py` |
| `evpn_asn`, `vrf_vxlan` | Numbers for the network of machines, when yours already uses `65009` or `99999` | `install-network.py` |

## The way in

| Key | What it is | Run again |
| --- | --- | --- |
| `public` | The public address of the first exit node: `address` with its prefix length, `gateway`, and the `vlan` on `underlay_interface`. Leave it out for a site on a private network. You cannot take it out later | `install-network.py` |
| `ssh_jump` | `true` makes the [jump host](../operate/jump-host.md), container 102. Also set it in `config.json` | `bootstrap-platform.py` |
| `jump_exempt_sources` | Networks that many members share. The jump host never locks them out after wrong keys | `bootstrap-platform.py` |
| `no_gateway` | `true` [leaves out the HTTPS gateway](../operate/without-dns-or-gateway.md). Also set it in `config.json` | `bootstrap-platform.py` |
| `issuer_addresses` | Private addresses of your identity provider, which the control plane may reach. Port 443 unless you write `address:port` | `bootstrap-platform.py --firewall` |
| `import_sources` | Addresses of the Proxmox VE hosts that the control plane may reach to [import machines](../operate/import-machines.md) | `bootstrap-platform.py --firewall` |
| `ipv6` | `prefix`, `peer.endpoint` and `peer.public_key` of the WireGuard peer that routes it, and optionally `tenants` and `mtu` (1280 to 1420) | `install-network.py` |
| `own_address` | Only on a private site: [its own public address](../install/private-site.md#your-own-address) | `install.sh` |
| `pairing_listener` | `true` opens the port where [private sites pair](../operate/pair-sites.md). It needs `public` and `agent_nodes` | `bootstrap-platform.py --firewall` |

## The nodes

| Key | What it is |
| --- | --- |
| `agent_nodes` | Nodes that connect to the control plane themselves, and not over SSH. Plugins need it |
| `agent_identity` | [Certificates](../operate/connect-nodes.md#use-certificates-in-place-of-tokens) for those nodes, in place of tokens |
| `plugins` | [Plugins](../operate/install-plugins.md): `name`, `version`, `url`, `sha256`, and optionally `network`, `env_file`, `memory_max`, `cpu_quota` and `tasks_max` |
| `fetch` | `true` makes the container for [image import](../operate/image-import.md). Also set it in `config.json` |
| `service_host` | `true` opens the firewall for the [service host](../operate/install-a-service-host.md), virtual machine 104. `install-service-host.py` sets it |
| `backup_target` | [The host for backups](../operate/back-up-the-control-plane.md) of the control plane: `address`, `port` and `host_key` |
| `apt_mirrors` | Package mirrors for new machines: `debian` and `ubuntu`. Security updates of Debian still come from Debian |
| `ssh_keys_only` | `true` turns off passwords for SSH on every node |
| `node_ssh_ca` | Lets people log in to the nodes as root with an SSH certificate: `key` is the CA's public key, and `principals` the names it takes. It needs `ssh_keys_only` |

## No public address

A site can run inside your own network, with no public address. Leave out `public` in the site file and
`public_address` in `config.json`. Then:

- Set `ssh_jump` in both files: machines get no public SSH port, so the jump host is the way in.
  `carrel -check-config` refuses a config with neither.
- Carrel answers on the first exit node's underlay address: HTTPS on 443, and the jump host on
  port 2222. Port 22 stays the node's own SSH. Connect from another host on that network.
- Point carrel's name (the host of `origin`) at that address in your own DNS. The certificate comes as in step 3 of the
  handbook: a DNS provider still gets one through DNS-01, or you place one.
- The entry takes only what arrives on `underlay_interface`, and on `uplink_interface` when the
  site file names one (a site that already names it takes the entry there after an upgrade).
- The exit nodes send the tenants' traffic out of their own uplink (`uplink_interface`, else the
  interface of the default route), masqueraded to the node's address.
- Carrel reaches no private address, so an issuer on your own network needs an opening:
  `"issuer_addresses": ["192.168.1.30"]` in the site file lets the control plane (CT 100) reach that
  address on port 443 (`"address:port"` for another port), and nothing else there. Then run
  `scripts/bootstrap-platform.py --firewall` on the first exit node. On a host installed from the
  stick, `carrel-setup` writes the key from the issuer's name. The control plane resolves that name
  through `infra_nameserver` (`1.1.1.1` by default) and reaches no resolver on a private address,
  so the name must be in public DNS (#1497). A release before this key does not know it: its
  `--firewall` closes the issuer again.
- Machines cannot reach carrel's HTTPS or any host on the underlay network: it stays closed to
  tenants. So a machine cannot call carrel itself, as the install line of `app_create` and
  `runner_create` do. The closed networks are the ones the uplink and the underlay had when
  `install-network.py` ran: run it again after an address change.
- A site with `public` cannot drop it in place: `install-network.py` refuses. Reinstall instead.
- Ports, public addresses, domains for members and the client VPN are off: `catalog_get` says so,
  and its `turn_on` names the row of the documentation.

## Related

- [config.json](config.md), for the control plane's own settings
- [Minimal install](../install/minimal-install.md)
- [Turn a feature on](../operate/turn-a-feature-on.md)
