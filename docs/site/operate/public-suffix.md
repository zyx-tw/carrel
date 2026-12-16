---
title: Give each tenant its own certificate limit
description: Set up a new site on a domain of the Public Suffix List, so that many tenants can publish names.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Let's Encrypt gives 50 new certificates a week for each registered domain. All tenants of a site share that number, and
Carrel stops at 30. On a domain that is on the [Public Suffix List](https://publicsuffix.org/), every tenant's name
counts as a registered domain of its own.

You need this only when many new tenants publish a name in the same week.

> [!WARNING]
> Do this on a new site only. After `domain` changes on a site that has published names, Carrel refuses every new
> gateway setup with `Invalid tenant domain`, until you put the old domain back.

## Before you begin

- A domain that has no other use, because tenants can get any name under it.
- A site that is not installed yet.

## Steps

1. Ask for the domain to be added to the list, with a pull request to
   [publicsuffix/list](https://github.com/publicsuffix/list). After it is merged, see if the published list has it:

   ```sh
   curl -s https://publicsuffix.org/list/public_suffix_list.dat | grep -x 'example.org'
   ```

   Let's Encrypt has its own copy of the list. Wait for one more release of Let's Encrypt after that.

2. Make a zone at Cloudflare for the domain, and a token that can edit the DNS of this zone only. Delete the records that
   are in it: Carrel changes only its own.

3. Follow the [minimal install](../install/minimal-install.md), with these in `config.json`:

   ```json
   "domain": "example.org",
   "domain_is_public_suffix": true,
   "origin": "https://carrel.example.org",
   "cloudflare_zone": "<the ID of the zone>",
   "cloudflare_token": "<the token>"
   ```

   Sign-in with an identity provider needs the address `https://carrel.example.org/oauth/callback` there too.

## Verify

[Publish a web service](../use/publish-a-web-service.md) as a member. Then look at its certificate:

```sh
echo | openssl s_client -connect web.alice.example.org:443 -servername web.alice.example.org 2>/dev/null |
  openssl x509 -noout -ext subjectAltName
```

It names `*.alice.example.org`, which is the tenant's own.

## Roll back

Until the first certificate, put the old values in `config.json` and restart Carrel. After that, the site keeps its
domain. To leave it, delete every published name first.

## Related

- [config.json reference](../reference/config.md)
- [Publish a web service](../use/publish-a-web-service.md)
