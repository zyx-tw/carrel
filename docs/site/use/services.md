---
title: Services that sleep
description: Run a container image that takes memory only while it has requests, with a schedule if you want one.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

A service is a container image that answers HTTP. It sleeps when nobody calls it, and wakes in less than
a second on the next request. You have no machine to look after.

## Before you begin

- An image for `linux/amd64` in a registry that needs no sign-in. It answers HTTP on one port.
- A site with services. `catalog_get` lists `services` under `available`.

> [!IMPORTANT]
> A service forgets its files when it wakes. Keep data in a database or on another machine.

## Steps

1. Ask your agent:

   > Deploy docker.io/traefik/whoami:latest as a service called hello on Carrel. It listens on port 80.

   It calls `service_deploy`:

   ```json
   { "service": "hello", "image": "docker.io/traefik/whoami:latest", "port": 80 }
   ```

   Then it waits with `service_get` until `state` is `deployed`.

2. Give it an address:

   > Publish the service hello as hello on Carrel.

   `domain_create` takes `"service": "hello"` in place of a machine and a port.

To deploy a new version, ask again with the new image. The old one answers until the new one does.

## Verify

```sh
curl -s https://hello.alice.example.org
```

## Set variables

> Give me the upload line for the environment of the service hello.

`service_update` with `"env": {}` answers with a line. Run it in the directory of your `.env` file. A new
version starts with the values.

## Call it on a schedule

> Call /tick of the service hello every 5 minutes on Carrel.

```json
{ "service": "hello", "name": "tick", "cron": "*/5 * * * *", "path": "/tick" }
```

That is `service_schedule_create`. `service_logs_get` shows the result of each call. The time is UTC
unless you give a `time_zone`, such as `Asia/Taipei`.

## Roll back

> Roll the service hello back.

`service_rollback` puts the version before live again, with the variables it had.

To delete a service, first delete its names with `domain_delete`. Then `service_delete` takes the name
again in `confirm`.

## If it fails

| What you see | Do this |
| --- | --- |
| `UNAUTHORIZED: authentication required` | The image does not exist, or it is private. `service_update` with `registry` gives Carrel a sign-in for it |
| `service was not ready` | The program does not answer on `port`, or it stopped. `service_logs_get` with `"build": true` shows what it printed |
| `Domains still point at this service` | Delete its names first |
| `No service host is configured` | The site has no services. Use [a machine](create-a-machine.md), or ask an admin to [install a service host](../operate/install-a-service-host.md) |

A version that fails never goes live.

## Related

- [`service_deploy`](../reference/tools-services.md#service-deploy)
- [`service_update`](../reference/tools-services.md#service-update), also to deploy on every push to GitHub
- [Publish a web service](publish-a-web-service.md), for a program on a machine
