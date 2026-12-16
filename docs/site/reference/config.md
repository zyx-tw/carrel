---
title: config.json
description: Every key of the control plane's configuration, with its type, its default and the release it came in.
type: reference
audience: site admins
---

`/etc/carrel/config.json`, in container 100, is one JSON object. Carrel reads it when it starts, so
every change needs a restart. [Change the configuration](../operate/change-the-configuration.md) has the steps.

- An unknown key or a refused value stops Carrel from starting.
- A default with a name in it is for a site whose `domain` is `example.org`.
- A key with no `since` is in v0.11.0 and later.
- A key whose name ends in `_file` takes a path in container 100 that the user `carrel` can read. The
  secret stays in that file.

This list comes from the code of {{version}}.

The smallest configuration of a site with its own identity provider:

```json
{
  "origin": "https://carrel.example.org",
  "domain": "example.org",
  "issuer": "https://sso.example.org/realms/lab",
  "oidc": {
    "admin_groups": ["carrel-admin"],
    "member_groups": ["carrel-member"]
  },
  "database": "/var/lib/carrel/carrel.db",
  "site": "lab",
  "public_address": "192.0.2.10",
  "nodes": [{ "name": "pve1", "target": "pve1" }]
}
```

{{config-keys}}

## Related

- [Change the configuration](../operate/change-the-configuration.md)
- [Configuration errors](../troubleshooting/configuration.md)
- [The site file, cluster.json](../../../sites/example/README.md)
