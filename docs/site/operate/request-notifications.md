---
title: Request notifications
description: Have Carrel post each request that waits for an admin to an address of yours, so your agent or chat tells you at once.
type: task
audience: site admins
verified: v0.84.0, 2026-12-19
---

Members ask for more quota, a domain, a public port, a public IP address or a site with
`request_create`. Carrel approves some of them itself. The rest wait on the Requests list of the
admin page until an admin decides.

With a request notification, Carrel posts each request that waits to an address you name, once.
Your own program, such as your agent or a chat bot, then tells you who asks for what and why. It
does not approve anything: you still decide with `request_approve` or `request_reject`.

## Before you begin

- Your site runs v0.84.0 or later.
- You have a root shell on the first exit node. The control plane is container 100 there.
- You have a program that takes an HTTP `POST` at an address the control plane reaches. It can be a
  private address: you name it, not a member.

## Turn it on

1. Make a secret: `whsec_` and at least 24 random bytes in standard base64.

   ```sh
   echo "whsec_$(openssl rand -base64 32)"
   ```

2. Add the address and the secret to `/etc/carrel/config.json` in container 100:

   ```json
   "operator_webhook": { "url": "https://ops.example.org/carrel", "secret": "whsec_..." }
   ```

3. Give your program the same secret.
4. Restart Carrel from the first exit node: `pct exec 100 -- systemctl restart carrel`.

## What Carrel sends

Each request that waits for an admin is one `POST` with the event type `request.pending`:

```json
{
  "type": "request.pending",
  "timestamp": "2026-12-19T08:00:00Z",
  "data": {
    "summary": "alice asks for quota vcpu from 16 to 24 (uses 12): training runs. The site has 128 vcpu left, 116 if all of the new limit is used",
    "tenant": "alice",
    "actor_username": "alice",
    "request": { "id": "c3ad0d3721a94648", "kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "training runs", "status": "pending" },
    "quota": { "used": { "vcpu": 12 }, "limit": { "vcpu": 16 }, "units": { "vcpu": "vCPU" } },
    "site_remaining": { "vcpu": 128, "memory_gib": 165.6, "disk_gib": 2230 },
    "site_remaining_if_used": { "vcpu": 116 },
    "url": "https://carrel.example.org/admin"
  }
}
```

- `quota` is what the tenant uses and may use now. The example shows 1 dimension; Carrel sends all of them.
- `site_remaining` is what the site can still allocate.
- `site_remaining_if_used` is what is left if the tenant uses all of the new limit. It is there for a
  quota request of vCPU, memory or disk. A quota is a limit, not a reservation.
- A field that Carrel cannot read at that moment is left out.

The headers `webhook-id`, `webhook-timestamp` and `webhook-signature` follow
[Standard Webhooks](https://www.standardwebhooks.com), as a member webhook does. Check the
signature with your secret. Keep the `webhook-id`s you have seen, and drop a repeat.

Carrel sends a request once. It sends nothing for a dry run, for a request it approves itself, or
for a request decided before it was sent. A failed delivery is tried again for about 7 hours, in
order.

## Verify

Ask for more quota as a member, without a date:

> Ask for 1 more vCPU on Carrel, because I am testing the request notification.

Your program gets 1 `request.pending`. Then reject the request with `request_reject`.

## Roll back

Remove `operator_webhook` from the configuration and restart the control plane. Carrel stops
sending. Requests still wait on the admin page.

## Related

- [Change the configuration](change-the-configuration.md)
- [Use Carrel from a program](../use/automate.md)
