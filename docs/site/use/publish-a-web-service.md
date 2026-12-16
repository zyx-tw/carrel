---
title: Publish a web service
description: Give a port on your machine an https address that anyone can open.
type: task
audience: members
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

2. Wait for the answer. It has the address: `https://hello.<your tenant>.<the site's domain>`. The first
   name in your tenant can take a few minutes, because the certificate is made then.

## Verify

Open the address from your own computer:

```sh
curl -s https://hello.alice.example.org
```

It prints what your program answers. With the example above, that is `It works`.

## Roll back

> Remove the name hello from Carrel.

Your agent finds the name's id with `domain_list` and calls `domain_delete`. The address stops
answering, and your machine is not changed.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| 502 from the address | Nothing answers on that port, or only on `127.0.0.1` | Log in and run `ss -ltn`. The line for your port must start with `0.0.0.0` or `*` |
| The name does not resolve | Your computer looked it up before it existed | Wait a few minutes and try again |
| The tool answers `unsupported` | The site has no public address, no gateway or no DNS provider | `catalog_get` has the reason. An admin turns it on |

## Limits

- The gateway speaks HTTP and WebSocket. For another protocol, open a port with `port_create`.
- Anyone who knows the address can open it. Put a sign-in in your program if it is not for everyone.
- `sub` is one label, or `*` for every name in your tenant that has no entry of its own.

## Related

- [`domain_create`](../reference/tools-network.md#domain-create)
- [`port_create`](../reference/tools-network.md#port-create)
- [Network tools](../reference/tools-network.md)
