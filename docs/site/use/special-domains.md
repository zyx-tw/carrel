---
title: Use a name outside your tenant
description: Ask for a name such as video.example.org, which is not under your tenant's own name, then publish a machine with it.
type: task
audience: members
verified: v0.81.0, 2026-12-19
---

Every tenant can [publish](publish-a-web-service.md) names under its own, such as `hello.alice.example.org`,
without asking. A name outside that, such as `video.example.org`, is a special domain: you ask for it once,
and somebody approves it.

## Before you begin

- [A machine](create-a-machine.md) with a program that answers HTTP, as in
  [Publish a web service](publish-a-web-service.md).
- A reason. The admin reads it.

## Steps

1. Ask your agent:

   > Request video.example.org on Carrel, for the course video site.

   It calls `request_create` with kind `domain`:

   ```json
   { "kind": "domain", "name": "video.example.org", "reason": "Course video site for the lab" }
   ```

2. Read `status` and `review` in the answer:

   - `approved`: go on to step 3.
   - `pending`: `review` says why an admin decides, such as
     `Names in example.org are shared by the lab; an admin decides`. Wait for the approval.

3. Once an admin approves it, ask:

   > Publish port 8080 of demo as video.example.org on Carrel.

   It calls `domain_create` with the whole name in place of `sub`:

   ```json
   { "name": "video.example.org", "machine": "demo", "target_port": 8080 }
   ```

`domain_list` shows the approved name under `special_domains`, with `state` `unused` or `in_use`.

## Verify

```sh
curl -s https://video.example.org
```

It prints what your program answers.

## Roll back

> Remove the name video.example.org from Carrel.

Your agent calls `domain_delete`:

```json
{ "domain": "video.example.org" }
```

The address stops answering. The approval stays with your tenant, so you can publish the name again
without asking. A name nobody publishes for 30 days goes back to the site: `domain_list` shows when, in
`release_at`.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `No special domain grant of this tenant covers this name; file request_create with kind domain first` | Nobody has approved the name yet, or you asked for another one | Wait for the approval, or ask for this name |

## Limits

- Other kinds take `kind`: `wildcard` for `*.lab.example.org`, `srv` for an SRV record that names one of
  your public ports, `delegated` for a zone open to your tenant alone.
- Carrel approves at once a name that is yours: in a zone open to your tenant alone, or in a zone with a
  TXT record `_carrel-owner.<name>` that says `carrel-tenant=<your tenant>`. A dry run tells you which.
- Carrel refuses names under another tenant, the site's own names and names another tenant holds.

## Related

- [Publish a web service](publish-a-web-service.md)
- [`request_create`](../reference/tools-network.md#request-create)
- [`domain_create`](../reference/tools-network.md#domain-create)
