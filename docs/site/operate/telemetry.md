---
title: Telemetry and alerts
description: Send Carrel's logs, metrics and traces to your collector, and the alerts that are worth having.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Carrel can send its logs, metrics and traces to any collector that takes OpenTelemetry over HTTP. It sends no alerts
itself: the system behind your collector does that.

## Before you begin

- An OTLP/HTTP collector that container 100 can reach. With a token, its address must be https.

## Steps

1. If the collector needs a token, write it to `/etc/carrel/telemetry-token` in container 100:

   ```sh
   pct enter 100
   install -o carrel -g carrel -m 600 /dev/stdin /etc/carrel/telemetry-token
   ```

   Paste the token, then press Enter and Ctrl+D.

2. Add the collector to [`config.json`](change-the-configuration.md), check the file and restart Carrel. Leave out the
   second key when there is no token:

   ```json
   "telemetry_url": "https://otel.example.org",
   "telemetry_token_file": "/etc/carrel/telemetry-token"
   ```

## Verify

Within a minute, the collector has metrics with `service.name=carrel`. `service.instance.id` is the name of your site.

## What Carrel sends

| Signal | What |
| --- | --- |
| Logs | Every warning and error, at most 20 a minute of each kind |
| Metrics | `carrel.node.*` for each node, and `carrel.backup.age`, once a minute |
| Traces | One span for each tool call: the tool, the result and the tenant's number. Never the arguments |

## Alerts

| Alert | Rule |
| --- | --- |
| The site is silent | No new `carrel.node.reachable` for 10 minutes. Let a system outside the site watch this |
| A node is away | `carrel.node.reachable` below 1 |
| The disk fills up | `carrel.node.storage.utilization` above 0.7, and urgent above 0.85 |
| The memory fills up | `carrel.node.memory.utilization` above 0.9 |
| No backup of the control plane | `carrel.backup.age` above 93600, which is 26 hours |
| The thin pool cannot be read | `carrel.node.storage.metadata_unreadable` is 1 |
| Something broke | Errors such as `reconcile_failed`, `backup_failed` or `certificate_issuance_failed` |

## Find the cause of an error

Every error that a member sees has an `error_id`. On the first exit node:

```sh
carrel tool error_get '{"error_id": "<the ID>"}'
```

It shows the call that failed, what Carrel logged, and the operation. The ID is also the trace ID in your collector.
Carrel keeps these for 30 days, and `error_list` shows the latest.

## Tell members about an outage

`/status` on your site shows each part and its last 30 days. After an outage, write a note with
`incident_create`: what happened, the effect, the cause and the fix. Every member can read it, so name no person and no
machine.

## Roll back

Take both keys out of `config.json` and restart Carrel. Nothing leaves the control plane then.

## If it fails

| What you see | Do this |
| --- | --- |
| `telemetry_export_failed` in the log, once a minute | The collector does not answer, or refuses the token. Nothing else in Carrel waits for it |

## Related

- [Error codes](../reference/errors.md)
- [config.json reference](../reference/config.md)
