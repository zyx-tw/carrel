---
title: Change the configuration
description: Edit config.json, check it before it takes effect, apply it, and go back if something is wrong.
type: task
audience: site admins
verified: v0.69.0, 2026-12-16
---

`config.json` holds the control plane's settings: the site's names, the sign-in, the nodes and every
optional feature. Carrel reads it once, when it starts.

## Before you begin

- You have a root shell on the first exit node. The control plane is container 100 there, and the file
  is `/etc/carrel/config.json` in it.
- You know the key you want to change. [config.json](../reference/config.md) lists them all.

> [!WARNING]
> Carrel does not start with a key it does not know or a value it refuses. Always run the check in
> step 3 before the restart.

## Steps

1. Keep a copy of the file that works:

   ```sh
   pct exec 100 -- cp -p /etc/carrel/config.json /etc/carrel/config.json.before
   ```

2. Edit the file. This opens it in container 100:

   ```sh
   pct exec 100 -- vi /etc/carrel/config.json
   ```

3. Check it as the user `carrel`, so the check also finds a file that user cannot read:

   ```sh
   pct exec 100 -- runuser -u carrel -- /usr/local/bin/carrel -check-config -config /etc/carrel/config.json
   ```

   It prints `{"configuration":"ok"}`. Anything else names the key to fix: see
   [Configuration errors](../troubleshooting/configuration.md).

4. Restart Carrel:

   ```sh
   pct exec 100 -- systemctl restart carrel
   ```

   The site is away for a few seconds. Running machines do not notice, and operations that were
   running continue after the restart.

## Verify

Ask the site for its health, with your site's name in the address:

```sh
curl -s https://carrel.example.org/healthz
```

It prints one line with `"status":"ok"`. While Carrel is starting, the gateway answers with an error:
try again after a few seconds.

## Roll back

Put the copy back, then check and restart as in steps 3 and 4:

```sh
pct exec 100 -- cp -p /etc/carrel/config.json.before /etc/carrel/config.json
```

## Limits

- Some features also need a change to the site file, `/etc/carrel/site.json` on the nodes.
  [Turn a feature on](../../operator-handbook.md#turn-a-feature-on) says which.
- An older release refuses keys that came after it. Before you roll Carrel back, look at `since` in
  [config.json](../reference/config.md) and remove newer keys.

## Related

- [config.json reference](../reference/config.md)
- [Themes](themes.md)
- [Configuration errors](../troubleshooting/configuration.md)
