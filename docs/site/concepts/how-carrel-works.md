---
title: How Carrel works
description: The parts of a site, who sees what, and what happens between a request and a running machine.
type: concept
---

## The parts of a site

A site is 1 Proxmox VE cluster, or 1 host, that Carrel manages. It has 3 parts:

| Part | Where it runs | What it does |
| --- | --- | --- |
| Control plane | Container 100 on the first exit node | Answers MCP and HTTP, keeps the records, checks quota and starts the work |
| Gateway | Container 101 on the first exit node | Ends HTTPS and sends each name to its machine |
| Node programs | Every Proxmox VE node | Make the machines, their disks and their networks |

An exit node is a node that sends the machines' traffic out. The first one also holds the site's
public address.

## Tenants

A tenant owns things: machines, networks, names, ports, snapshots and saved SSH keys. You get a
tenant of your own the first time you sign in. A project can have a tenant that several people share.

Each tenant has:

- A quota, which caps the sum of its machines' vCPU, memory and disk.
- A private network. Machines in one tenant reach each other. Another tenant's machines do not reach
  them unless both sides agree, or the owner publishes a port or a name.
- Names under `*.<tenant>.<domain>`.

## Members and admins

A member works inside their own tenants. An admin also runs the site: nodes, quotas and other
people's requests. The sign-in decides which one you are, from the groups in your account. An agent
has the rights of the person who signed it in, and no more.

## From a request to a machine

1. Your agent calls `machine_create`.
2. Carrel checks the request and the quota, and reserves the resources.
3. It picks a node and starts an operation. An operation is a job with an id, so a lost connection
   does not stop it.
4. The node makes the machine from a prepared image and starts it.
5. Carrel waits until SSH answers and the first boot has finished, then returns the SSH command.

A call waits up to 55 seconds. When the work takes longer, the answer has the operation's id, and
`operation_get` waits for the rest.

## Limits

- 1 site is 1 Proxmox VE cluster.
- A machine's disk can grow and never shrinks.
- The first boot of a VM runs once. An admin must never change the cloud-init instance ID of a VM on the node: the first
  boot would run again and make new SSH host keys.
- Carrel does not look inside a running machine. A machine that is `ready` has working SSH, and
  that says nothing about the programs you run on it.

## Related

- [Create a machine](../use/create-a-machine.md)
- [Core tools](../reference/tools-core.md)
- [The design, in full](../../../PLAN.md)
