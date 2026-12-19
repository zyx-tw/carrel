---
title: Connect machines to each other
description: Choose which machines may reach each other, allow another tenant, and make private networks.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

Your machines reach each other from the start, and no other tenant reaches them. Use the name
`<machine>.<tenant>.internal`, such as `db.alice.internal`. The names work only between machines.

| You want | Use |
| --- | --- |
| Only the app may reach the database | [A restricted machine](#let-only-one-machine-in) |
| A machine of another tenant may reach one port | [A permission](#let-another-tenant-in) |
| A second network for an experiment | [A private network](#make-a-private-network) |
| Change which machines hold your virtual address | [A virtual address](#keep-an-address-for-more-than-one-machine) |

## Before you begin

- 2 [machines](create-a-machine.md). The examples call them `demo` and `db`.

## Let only one machine in

> On Carrel, let only demo reach db, on TCP port 5432.

Your agent calls `deployment_apply`:

```json
{
  "access": [{ "machine": "db", "network_access": "restricted", "confirm": "db" }],
  "connections": [{ "from": "demo", "to": "db", "port": 5432, "protocol": "tcp" }]
}
```

SSH to `db`, and the ports and names you published, still work. The new rules take up to 10 seconds
after the answer. Connections that are open already can stay open.

## Let another tenant in

The owner of the machine that is reached gives the permission:

> Let the machine shared of the tenant vision reach port 5432 of db on Carrel.

```json
{ "machine": "db", "port": 5432, "from_tenant": "vision", "from_machine": "shared" }
```

That is `peer_create`. Without `from_machine`, every machine of the tenant gets in. Use it with care.

## Make a private network

> Make a private network called lab-net on Carrel and connect demo and db to it.

Your agent calls `network_create`, then `machine_nic_attach` for each machine. Each one gets a second
network card with a fixed address, without a restart. `nics` in the answer has the address.

A private network has no way out and no filter. For software that gives out its own addresses, such as
Mininet, ask for `"mode": "raw_l2"`.

## Keep an address for more than one machine

Carrel no longer gives out new virtual addresses. A tenant that has one keeps it, and it works as before.

> Let demo and db hold the virtual address api on Carrel.

`vip_create` with the name of the address you have sets the machines that may use it. Carrel only allows those
machines to use it. `keepalived` or `kube-vip` on them decides who has it. Use unicast in `keepalived`: multicast does
not pass.

## Verify

Start a small server on `db` with `python3 -m http.server 5432`. Then, on `demo`:

```sh
curl -s -o /dev/null -m 5 -w '%{http_code}\n' http://db.alice.internal:5432
```

It prints `200` when the way is open, and `000` after 5 seconds when it is closed.

## Roll back

| To undo | Ask for |
| --- | --- |
| A restricted machine | `deployment_apply` with `"network_access": "tenant"` and the same `confirm` |
| A permission or a connection | `peer_list` for the `id`, then `peer_delete` |
| A private network | `machine_nic_detach` for each machine, then `network_delete` |
| A virtual address | `vip_delete` |

## If it fails

| The answer says | Do this |
| --- | --- |
| `Network still has attached NICs` | Detach every machine first |
| `Source tenant not found` | Check the name of the other tenant. Its owner sees it in `whoami` |
| Nothing, but the port does not answer | Wait 10 seconds. Then check that the program listens on `0.0.0.0` |

## Limits

- `restricted` does not filter a private network. Every machine on the same one gets in there.
- Your quota has 4 private networks.
- New virtual addresses and new public addresses are no longer offered. The ones a tenant has keep working.

## Related

- [`deployment_apply`](../reference/tools-core.md#deployment-apply)
- [`peer_create`](../reference/tools-network.md#peer-create)
- [Open a port](open-a-port.md), for people outside the site
