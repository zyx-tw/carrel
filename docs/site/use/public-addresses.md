---
title: A public address for a machine
description: Ask for a public IPv4 address of your own, and point it at a machine for standard ports or port ranges.
type: concept
audience: members
---

Most machines share the site's address: [a name](publish-a-web-service.md) for a website, or
[a port](open-a-port.md) with a number the site picks. Some services need an address of their own: DNS on
port 53, HTTPS with their own certificate, a range of ports, or their own source address for outbound
traffic. For those, your tenant can hold a public address.

Addresses are few, so an admin approves each one. A site offers them only when its admin gave Carrel a pool:
`catalog_get` shows `public_ips` with `offered` and `free`.

## The idea

| You say to your agent | It calls |
| --- | --- |
| Request a public address on Carrel, for a DNS server that must answer on port 53. | `request_create` with kind `public_ip` and a `reason` |
| Which public addresses do I hold? | `public_ip_list` |
| Point my public address at demo, ports udp/53 and tcp/53. | `public_ip_attach` |
| Take my public address off demo, and give it back. | `public_ip_delete` |

After the approval, your tenant holds an address of the pool until you give it back. `public_ip_attach`
works like an elastic IP:

```json
{ "machine": "demo", "ports": ["udp/53", "tcp/53"] }
```

- The internet reaches the machine on the listed ports of the address. `["all"]` opens every port, and
  the default is `["tcp/22"]`.
- The machine's outbound traffic leaves from the address.
- The machine keeps its private address. Nothing changes inside it.
- Attaching again moves the address to another machine, or changes its ports.

## Limits

- A machine holds one public address at most.
- Deleting the machine takes the address off it. Your tenant still holds the address.
- Your other machines cannot reach the address. Use the private address between them.
- Outbound TCP port 25 stays blocked.
- A site with no pool answers `This site offers no public addresses`.

## Related

- [Open a port](open-a-port.md)
- [Publish a web service](publish-a-web-service.md)
- [`request_create`](../reference/tools-network.md#request-create)
- [`public_ip_attach`](../reference/tools-network.md#public-ip-attach)
