---
title: A public address for a machine
description: Point the public IPv4 address your tenant holds at a machine, for standard ports or port ranges.
type: concept
audience: members
---

Most machines share the site's address: [a name](publish-a-web-service.md) for a website, or
[a port](open-a-port.md) with a number the site picks. Some services need an address of their own: DNS on
port 53, HTTPS with their own certificate, a range of ports, or their own source address for outbound
traffic. A tenant that holds a public address keeps it, and it works as before.

Carrel no longer gives out new public addresses. For a new service, use [a name](publish-a-web-service.md) or
[a port](open-a-port.md).

## The idea

| You say to your agent | It calls |
| --- | --- |
| Which public addresses do I hold? | `public_ip_list` |
| Point my public address at demo, ports udp/53 and tcp/53. | `public_ip_attach` |
| Take my public address off demo, and give it back. | `public_ip_delete` |

Your tenant holds its address until you give it back. `public_ip_attach` works like an elastic IP:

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
- An address you give back does not come back: new ones are no longer offered.

## Related

- [Open a port](open-a-port.md)
- [Publish a web service](publish-a-web-service.md)
- [`public_ip_attach`](../reference/tools-network.md#public-ip-attach)
