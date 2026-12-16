---
title: Run without a DNS provider or a gateway
description: Leave out what your site does not need, and bring it back later.
type: task
audience: site admins
verified: v0.73.0, 2026-12-17
---

Carrel can work without access to your DNS, and without the HTTPS gateway. Machines, networks and public ports do not
need either.

| You leave out | What stops | What you do yourself |
| --- | --- | --- |
| The DNS provider | Names under the domain of the site, such as `web.alice.example.org` | The DNS record and the certificate of Carrel's own name |
| The gateway | All web addresses, also Carrel's own | A way to reach Carrel, such as another site or your own proxy |

## Before you begin

Know how to [change the configuration](change-the-configuration.md), and have root on the first exit node.

## Without a DNS provider

Leave `cloudflare_zone` and `cloudflare_token` out of `config.json`, both of them. Then place a certificate as in step 7 of
the [minimal install](../install/minimal-install.md#steps), and do that again before it ends. From 30 days before, the log
has `origin_certificate_expiring`.

Decide this before the first person registers. With a provider, Carrel compares the name of each new tenant with your DNS
records. Without one, it cannot.

To add a provider later, put both keys in and restart Carrel. It gets a certificate of its own when a third of the life
of yours is left.

Do not take the provider away while people have names under the domain. Those names keep working until their certificates
end.

## Without the gateway

1. Remove every published name with `domain_delete`. Names for game servers (SRV) can stay.

2. Add this to `/etc/carrel/site.json` and to `config.json`:

   ```json
   "no_gateway": true
   ```

3. Take the web server out of container 101. The container stays, because it answers DNS for the machines:

   ```sh
   pct exec 101 -- systemctl disable --now caddy
   pct exec 101 -- rm /usr/local/bin/caddy
   python3 scripts/bootstrap-platform.py --admin-key admin.pub
   pct exec 100 -- systemctl restart carrel
   ```

## Verify

`catalog_get` with `"detail": "full"` says why a feature is off:

- `site_names` without a DNS provider.
- `domains` without the gateway: `The site has no HTTPS gateway (no_gateway)`.

A machine can still look names up.

## Roll back

To bring the gateway back, take `no_gateway` out of both files. Then run the last two commands of step 3.
`bootstrap-platform.py` installs the web server again, and the names come back.

## If it fails

| What you see | Do this |
| --- | --- |
| `no_gateway is set and 1 published names remain` in the log, and Carrel does not start | Take `no_gateway` out of `config.json` again, start Carrel and remove the names first |
| `bootstrap-platform.py` stops and prints two commands for container 101 | Run them, as in step 3 |
| `origin_certificate_missing` in the log | There is no certificate for Carrel's own name. Place one |

## Related

- [config.json reference](../reference/config.md)
- [Use a public-suffix domain](public-suffix.md)
