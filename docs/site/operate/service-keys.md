---
title: Service keys
description: Set the key that seals webhook secrets and service environments, and replace it without losing one.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

Carrel seals the secrets of webhooks, and the environments of services, with `service_env_key`. Without it,
members can use neither.

## Before you begin

- You know how to [change the configuration](change-the-configuration.md).

> [!WARNING]
> Keep the key in your password manager. Without it, nobody can open the sealed values in a backup.

## Set the key

1. Make a key:

   ```sh
   openssl rand -base64 32
   ```

2. Put it in `config.json` as `service_env_key`, check the file and restart Carrel.

## Replace the key

1. Make a new key. In `config.json`, move the old one to `service_env_old_keys`:

   ```json
   "service_env_key": "<the new key>",
   "service_env_old_keys": ["<the old key>"]
   ```

2. Check the file and restart Carrel.

3. Count what the old key still seals, then seal it with the new one:

   ```sh
   reseal='pct exec 100 -- runuser -u carrel -- /usr/local/bin/carrel
     -config /etc/carrel/config.json -reseal-service-values'
   $reseal -dry-run
   $reseal
   ```

   The first prints `{"counts":{"old:0":1},"dry_run":true,"resealed":0}`. The second prints how many it
   sealed again.

4. Run `$reseal -dry-run` again. When it shows no `old:0`, take `service_env_old_keys` out of the file and
   restart Carrel.

## Verify

`$reseal -dry-run` counts everything under `current`. `webhook_test` on a webhook of yours still works.

## Roll back

Before step 4 of the replacement, swap the two keys and run `$reseal` again.

## Limits

- A service host seals the environments of its services with a key of its own. They show under `host`, and
  this command does not touch them.
- Old backups of the control plane still need the old key.

## If it fails

| What you see | Do this |
| --- | --- |
| `Webhooks need service_env_key on this platform` | Set the key |
| A count under `none` | No key opens these values. Their owners have to upload them again |
| `the control plane holds another key for this host` in the log of `carrel-svcd` | The service host was made again. Compare the fingerprint in that log, run `carrel -trust-service-host-key <host>=<fingerprint>` in container 100, and let members upload their environments again |

## Related

- [Install a service host](install-a-service-host.md)
- [config.json reference](../reference/config.md)
- [Use Carrel from a program](../use/automate.md), for webhooks
