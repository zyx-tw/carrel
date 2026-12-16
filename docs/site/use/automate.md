---
title: Use Carrel from a program
description: Call the tools over HTTP, read what happens as a stream, and get events at your own address.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

Every tool is also an HTTP address. A script needs no agent and no MCP client. In a shell,
[the command line](command-line.md) is easier.

## Before you begin

- An access token of yours in `TOKEN`. It is the one an OAuth client gets from the site: register at
  `/oauth/register`, then use the authorization code flow with PKCE. The addresses are in
  `/.well-known/oauth-authorization-server`.

## Call a tool

Send the tool's arguments as JSON:

```sh
curl -s -X POST https://carrel.example.org/v1/tools/machine_get \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"machine": "demo"}'
```

| Status | Meaning |
| --- | --- |
| 200 | It ran. A tool with an `operation` in the answer can still fail: read its `state` |
| 400 | `invalid`: `details` names the argument |
| 401 | The token is missing or has ended |
| 403 | `forbidden` |
| 404 | `not_found`: no such thing, or no tool that you may run |
| 409 | `conflict` |
| 503 | `unavailable`: try again later |

Some work takes longer than one request. Send `"wait_seconds": 0` to get the `operation` at once, then read
`GET /v1/operations/<id>` until `done` is `true`.

`GET /v1/tools` lists the tools you may run. `GET /openapi.json` describes every address.

## Read events as a stream

```sh
curl -N https://carrel.example.org/v1/events -H "Authorization: Bearer $TOKEN"
```

Each event has an `id`, a type and its data. After a break, send the last `id` in the header
`Last-Event-ID` to get what you missed, up to 7 days back.

| Event | When |
| --- | --- |
| `app.release.live`, `app.release.failed` | A new version of an app answers, or it did not start |
| `app.build.failed` | An app did not build on its machine |
| `service.version.ready`, `service.version.failed` | A version of a service was built, or was not |
| `machine.operation.succeeded`, `machine.operation.failed` | Work on a machine or a snapshot ended |
| `plugin.object.final` | Something a plugin keeps, such as a job, will not change again |
| `quota.warning` | You use 90% of a limit |

## Get events at your own address

1. Ask your agent:

   > Send the events app.release.failed of Carrel to https://hooks.example.org/carrel.

   `webhook_create` takes `url` and `types`. Without `types` you get every event.

2. Save the `secret` from the answer. Carrel shows it only once.

3. In your program, check the header `webhook-signature` with that secret. The messages follow
   [Standard Webhooks](https://www.standardwebhooks.com), which has a library for most languages.

Carrel sends events in order, and tries a failed one again for about 7 hours. `webhook_rotate` gives you a
new secret, and the old one also works for 24 hours.

## Verify

> Test my webhook on Carrel.

`webhook_test` sends one event and shows the `status` your address answered with. `"delivered": true` means
that it accepted the event.

## Roll back

`webhook_delete` takes the `id` from `webhook_list` in `webhook`. Carrel stops at once.

## If it fails

| What you see | Do this |
| --- | --- |
| `url must be an https URL with no user, query or fragment` | Take `?...` out of the address. The signature proves who sent it |
| `the URL resolves to an address that is not public` | Use an address that the internet can reach |
| `Webhooks need service_env_key on this platform` | An admin has to set `service_env_key` |
| `rate_limited` | Too many sign-ins or registrations from your address. Register one client and keep its `client_id` |

## Related

- [HTTP addresses](../reference/http.md)
- [Tools](../reference/tools.md)
