---
title: Apps that sleep when idle
description: Run a container image as an app that takes memory only while it has requests, with a schedule if you want one.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

An app made from a container image sleeps when nobody calls it, and wakes in less than a second on the
next request. It runs on the site's service host, so you have no machine to look after. The same app tools
reach it and [an app on a machine](deploy-an-app.md).

## Before you begin

- An image for `linux/amd64` in a registry that needs no sign-in. It answers HTTP on one port.
- A site with services. `catalog_get` lists `services` under `available`.

> [!IMPORTANT]
> An app that sleeps forgets its files when it wakes. Keep data in a database or on another machine.

## Steps

1. Ask your agent:

   > Run docker.io/traefik/whoami:latest as an app called hello on Carrel. It listens on port 80.

   It calls `app_create` with an image:

   ```json
   { "name": "hello", "image": "docker.io/traefik/whoami:latest", "port": 80 }
   ```

   Then it waits with `app_get` until `state` is `deployed`.

2. Give it an address:

   > Publish the app hello as hello on Carrel.

   `domain_create` takes `"service": "hello"` in place of a machine and a port.

To deploy a new version, ask again with the new image. `app_deploy` takes it. The old version answers
until the new one does.

## Verify

```sh
curl -s https://hello.alice.example.org
```

## Set variables

> Make an environment set for the app hello and give me its upload line.

The variables come from an [environment set](environment-sets.md). `access_update` with `env` grants the
set to `hello`, then `env_upload` answers with a line. Run it in the directory of your `.env` file. A new
version starts with the values. An app that sleeps reads one set.

## Call it on a schedule

> Call /tick of the app hello every 5 minutes on Carrel.

```json
{ "app": "hello", "name": "tick", "cron": "*/5 * * * *", "path": "/tick" }
```

That is `app_schedule_create`. `app_logs_get` shows the result of each call. The time is UTC unless you
give a `time_zone`, such as `Asia/Taipei`.

## Roll back

> Roll the app hello back.

`app_rollback` puts the version before live again, with the variables it had.

To delete the app, first delete its names with `domain_delete`. Then `app_delete` takes the name again in
`confirm`.

## If it fails

| What you see | Do this |
| --- | --- |
| `UNAUTHORIZED: authentication required` | The image does not exist, or it is private. `app_update` with `registry` gives Carrel a sign-in for it |
| `service was not ready` | The program does not answer on `port`, or it stopped. `app_logs_get` with `"build": true` shows what it printed |
| `Domains still point at this service` | Delete its names first |
| `No service host is configured` | The site has no services. Use [a machine](create-a-machine.md), or ask an admin to [install a service host](../operate/install-a-service-host.md) |

A version that fails never goes live.

## Related

- [`app_create`](../reference/tools-apps.md#app-create)
- [`app_update`](../reference/tools-apps.md#app-update), also to deploy on every push to GitHub
- [Publish a web service](publish-a-web-service.md), for a program on a machine
