---
title: Publish a web service
description: Give a port on your machine an https address that anyone can open.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

The site's gateway takes care of the name, the certificate and HTTPS. Your program only has to answer
plain HTTP on a port.

## Before you begin

- [A machine](create-a-machine.md) that is running.
- A program on it that answers HTTP. To try this page without one, log in to the machine and run:

  ```sh
  mkdir -p ~/site && echo 'It works' > ~/site/index.html
  python3 -m http.server 8080 --directory ~/site
  ```

> [!IMPORTANT]
> Your program must listen on `0.0.0.0`, not on `127.0.0.1`. The gateway reaches it over the network.

## Steps

1. Ask your agent:

   > Publish port 8080 of demo as hello on Carrel.

   It calls `domain_create`:

   ```json
   { "machine": "demo", "sub": "hello", "target_port": 8080 }
   ```

2. Read the address in `url`. It is the name you chose, then your tenant and the site's domain, such as
   `https://hello.alice.example.org`. The first name in your tenant takes longer than the next ones,
   because the certificate is made then.

3. Read `reachability` too. Carrel opened the address, and `saw` says what came back. When `state` is
   `unreachable`, `fix` says what to do.

## Verify

Open the address from your own computer:

```sh
curl -s https://hello.alice.example.org
```

It prints what your program answers. With the example above, that is `It works`.

## Roll back

> Remove the name hello from Carrel.

Your agent calls `domain_delete` with the whole name:

```json
{ "domain": "hello.alice.example.org" }
```

The address stops answering. Your machine and the program on it are not changed.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| 502 from the address, or `the gateway reached nothing` | Nothing answers on that port, or only on `127.0.0.1` | Log in and run `ss -ltn`. The line for your port must start with `0.0.0.0` or `*` |
| 404 from the address with an empty page | The gateway has no such name. It was deleted, or it is less than a second old | `domain_list` shows your names |
| `does not match pattern` for `sub` | The name has a capital letter, a dot or an underscore | Use lower-case letters, digits and dashes, and start with a letter |
| `Machine not found in this tenant` | The machine's name is wrong, or it belongs to another tenant | `machine_list` shows your machines |
| `This site does not support site_names` | The site has no DNS provider | Ask an admin to turn it on, or [open a port](open-a-port.md) |

## Limits

- The gateway passes on HTTP and WebSocket. For another protocol, [open a port](open-a-port.md).
- Anyone who knows the address can open it. Put a sign-in in your program if it is not for everyone.
- `sub` is one label. `"*"` takes every name in your tenant that has no entry of its own, for a program
  that looks at the host name itself.
- Your quota has a number of names. `quota_get` shows what is left.

## Related

- [`domain_create`](../reference/tools-network.md#domain-create)
- [`domain_delete`](../reference/tools-network.md#domain-delete)
- [Open a port](open-a-port.md)
