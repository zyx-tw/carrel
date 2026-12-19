---
title: Core, driver or service
description: The three places a feature can live in Carrel, and the three questions that decide which one.
type: concept
audience: plugin authors
---

Every part of Carrel is one of three things. Decide which before you write a new feature, and when you
review one.

| Class | What it is | Examples |
|---|---|---|
| Core | Decides what tenants share, and enforces isolation, ownership and cleanup | quota, machines, networks, names, ports, tenants, accounts |
| Driver | Connects a core interface to hardware or an outside system | Proxmox VE nodes, storage, NetBox, telemetry, an identity provider |
| Service | Something a member asks for by name, built only on core interfaces | snapshots, backups, freeze, hpc, databases, apps |

## The three questions

Ask them in order. The first yes decides.

1. **Does it allocate or isolate something tenants share?** It writes quota, names, ports, addresses,
   networks or tenants, or decides who may act on what. Then it is core, even when a member calls it.
2. **Does it connect a core interface to hardware or an outside system?** Then it is a driver.
3. **Can a member name it, and does it use only core interfaces?** Then it is a service.

A member seeing a tool does not make it a service: `machine_create` is a member tool, and it is core,
because question 1 comes first.

## Two things that do not change the class

- **Shipped with a release or installed later.** A service that ships with Carrel is still a service.
- **Privilege.** Shipping with Carrel gives no privilege. A service that needs a privileged step declares
  it through the plugin SDK, and core does the step and charges the quota.

## The rule for our own code

Our own drivers and services use the public plugin SDK
([`carrel-plugins/sdk`](https://github.com/zyx-tw/carrel-plugins)) and nothing else. No back door: a
service does not import core packages, and core does not name a service.

When the SDK cannot do what a service needs, add the capability to the SDK. Do not move the service into
core. Some services still live in core because the SDK lacks a capability. Each has an open issue for
the capability and one for the move.

Two alint rules enforce the import side: `plugins-use-the-public-sdk` and
`agent-does-not-import-the-control-plane`. A third, `core-does-not-name-plugins`, keeps core from
naming a plugin or its quota dimensions: core reads the plugin's own report instead.

## Limits

- The driver class exists only where core has an interface for it. Compute, storage and network are still
  inside the node agent, so they are core until their interface exists.
- The SDK cannot yet own a machine, act inside a guest, keep an object with no machine, hold site-wide
  state, run on a schedule or count quota per site. Services that need these stay in core until the SDK
  has them.

## Related

- [Write a plugin](write-a-plugin.md)
- [The plugin contract](contract.md)
