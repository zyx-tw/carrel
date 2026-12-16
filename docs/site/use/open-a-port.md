---
title: Open a port
description: Let people outside the site reach a TCP or UDP port of your machine.
type: task
audience: members
verified: v0.69.0, 2026-12-16
---

Use this for anything that is not a website: a database client, a game server, a custom protocol. The
site gives your port a public number, and passes what arrives there to your machine.

For a website, give the port a name and HTTPS instead. The
[member guide](../../member-guide.md#everyday-requests) has the request.

## Before you begin

- [A machine](create-a-machine.md) that is running.
- A program on it that listens on the port. To try this page without one, log in to the machine and run:

  ```sh
  mkdir -p ~/site && echo 'It works' > ~/site/index.html
  python3 -m http.server 8080 --directory ~/site
  ```

> [!IMPORTANT]
> Your program must listen on `0.0.0.0`, not on `127.0.0.1`. Traffic reaches it over the network.

## Steps

1. Ask your agent:

   > Open TCP port 8080 of demo on Carrel.

   It calls `port_create`:

   ```json
   { "machine": "demo", "port": 8080, "proto": "tcp" }
   ```

2. Read the address in `endpoint`, such as `carrel.example.org:20031`. The site picks the public
   number.

3. Read `reachability` too. Carrel tried to connect from outside, and `state` says how that went. It
   cannot try a UDP port, so that one says `not_checked`.

## Verify

Connect from your own computer, with the address you got:

```sh
curl -s http://carrel.example.org:20031
```

It prints what your program answers. With the example above, that is `It works`.

## Roll back

> Close that port on Carrel.

Your agent finds the port's id with `port_list` and calls `port_delete`:

```json
{ "port_id": "3-20031-tcp" }
```

The address stops answering. Your machine and the program on it are not changed.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `Connection refused` | Nothing listens on that port, or only on `127.0.0.1` | Log in and run `ss -ltn`. The line for your port must start with `0.0.0.0` or `*` |
| `reachability` says `unreachable` | The program or the firewall in your machine does not answer yet | Do what `fix` says, and connect again after a minute |
| `No special port grant of this tenant covers this public port` | You asked for a public number of your own, such as 25565 | Ask an admin for it with `port_request`, and try again after the approval |

## Limits

- Anyone can connect to the port. Put a password or a key in your program.
- Your quota has a number of public ports. The SSH port of each machine is one of them.

## Related

- [`port_create`](../reference/tools-network.md#port-create)
- [`port_request`](../reference/tools-network.md#port-request)
- [Network tools](../reference/tools-network.md)
