---
title: Show the site in NetBox
description: Keep machines, networks, addresses and published ports of the site up to date in your NetBox.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Carrel can write what it knows to [NetBox](https://netboxlabs.com/oss/netbox/) every 5 minutes, and a few seconds after
each change. It goes one way: a change in NetBox changes nothing in Carrel, and Carrel puts its own objects back.

## Before you begin

- NetBox 4.5 or newer, at an address that container 100 can reach.
- An admin of that NetBox.

## Steps

1. In NetBox, make these, with the same names as in step 3:

   - an **owner**, such as `carrel`. Carrel changes and deletes every object of this owner, so give it to nothing
     else;
   - a **cluster** with that owner, such as `carrel`;
   - a **custom field** `vmid` of the type integer, on virtual machines;
   - an **API token** with the [rights below](#rights-of-the-token).

2. Write the token to a file in container 100 that only `carrel` can read:

   ```sh
   pct enter 100
   install -o carrel -g carrel -m 600 /dev/stdin /etc/carrel/netbox-token
   ```

   Paste the token, then press Enter and Ctrl+D.

3. Add NetBox to [`config.json`](change-the-configuration.md), check the file and restart Carrel:

   ```json
   "netbox": {
     "enabled": true,
     "url": "https://netbox.example.org",
     "token_file": "/etc/carrel/netbox-token",
     "cluster": "carrel",
     "owner": "carrel",
     "vmid_field": "vmid"
   }
   ```

## Verify

Within a minute, NetBox lists every machine as `<machine>.<tenant>`. In Carrel, `machine_get` with
`"detail": "full"` shows `netbox.last_synced`.

## What you find in NetBox

| In Carrel | In NetBox |
| --- | --- |
| A machine | A virtual machine with its processors, memory, disks, interfaces and address |
| A tenant | A tenant `Carrel: <name>` |
| A tenant's network | A prefix, and an L2VPN with its number |
| A private network | A prefix in a VRF of its own |
| A port or a name that is published | A service on the virtual machine |
| A virtual address | An address with the role VIP |
| An image | A platform `Carrel: <image>` |

## Optional settings

| Key in `netbox` | Use |
| --- | --- |
| `device_field` | The custom field of a device that has the Proxmox VE name of the node, when the device is called something else |
| `vrf` | The name of the shared VRF. `Carrel` without it |
| `tenant_group` | A tenant group that every tenant joins |
| `subject_field` | A text field on tenants for the person's ID at your identity provider. A NetBox permission can use it to show people their own |
| `tunnel_group` | A tunnel group with the same owner. Carrel then also shows the VPN of each tenant |

## Rights of the token

| Objects | Rights |
| --- | --- |
| Virtual machines, their interfaces and disks; IP addresses, prefixes, VRFs, services, FHRP groups; platforms, MAC addresses; tenants; L2VPNs | View, add, change, delete |
| FHRP group assignments | View, add, delete |
| Devices, clusters, owners | View |
| With `tunnel_group`: tunnels and device interfaces | View, add, change, delete |
| With `tunnel_group`: tunnel terminations | View, add, delete |
| With `tunnel_group` or `tenant_group`: the group | View |

Limit each right to the owner in NetBox, with the constraint `owner`.

## Roll back

Take `netbox` out of `config.json` and restart Carrel. The objects stay in NetBox. Delete them there: they all have the
owner.

## If it fails

| What you see | Do this |
| --- | --- |
| `netbox_sync_failed` with `returned 403` in the log | The token is wrong, or it lacks a right |
| `last_error` in `machine_get` | Only this machine is not in order. The text says why, such as a name that somebody else uses in NetBox |

The log is `pct exec 100 -- journalctl -u carrel`.

## Related

- [config.json reference](../reference/config.md)
