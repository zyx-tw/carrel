---
title: Install a service host
description: Add the machine that runs members' container images, with one command on the first exit node.
type: task
audience: site admins
verified: v0.73.2, 2026-12-16
---

[Services](../use/services.md) run on a service host: a virtual machine of the platform, apart from the
members' machines and from your nodes. One command makes it, and the same command repairs and upgrades it.

## Before you begin

- A root shell on the first exit node, and the release that the site runs, unpacked there as in step 1 of
  [Minimal install](../install/minimal-install.md#steps).
- The ID 104 is free. Carrel keeps the IDs 100 to 199 for itself.
- 4 CPUs, 8 GiB of memory and 40 GiB of disk on that node. Step 1 shows how to take less.
- Nested virtualization is on. This prints `Y` or `1`:

  ```sh
  cat /sys/module/kvm_*/parameters/nested
  ```

Carrel restarts once, so the site is away for a few seconds.

## Steps

1. In the directory of the release, run:

   ```sh
   python3 scripts/install-service-host.py
   ```

   For a smaller machine, add `--cores 2 --memory 4096 --disk 30`. The size counts only when the machine is
   new. The last line is:

   ```
   install-service-host: ready: the service host at 10.200.0.20 takes services
   ```

2. To let members set variables for a service, also set the [service key](service-keys.md).

## What it changes

- `/etc/carrel/site.json` gets `"service_host": true`, and the firewall opens for the new machine: to the
  control plane's port 8080, to what the site publishes, and to the internet. Your nodes, your
  `protected_addresses` and the members' networks stay closed to it.
- Virtual machine 104, `carrel-services`, runs `carrel-svcd`. Only the gateway reaches its port 8090.
- `config.json` gets the host under `service_hosts`, with the SHA-256 of its token. The token itself stays
  on the host.

> [!WARNING]
> Never publish port 8090 of a service host with `domain_create` or `port_create`. Who reaches that port
> can call every service on the host.

## Verify

> Run docker.io/traefik/whoami:latest as an app called hello on Carrel. It listens on port 80.

`app_get` shows `"state": "deployed"`, and `"host": "connected"`.

## Upgrade it

`carrel upgrade apply` does not touch the service host. After an upgrade, unpack the new release and run
the command of step 1 again. It keeps the machine, its token and every service, and replaces only the
programs that changed. Services that are awake stop, and wake again on the next request.

## Roll back

This removes the service host. Delete the apps that sleep when idle first with `app_delete`.

1. Take `service_hosts` out of `config.json`, as in
   [Change the configuration](change-the-configuration.md).

2. Set `"service_host": false` in `/etc/carrel/site.json`. Then close the firewall:

   ```sh
   python3 scripts/bootstrap-platform.py --firewall
   ```

3. Check that 104 is the service host, then delete it. Its disk does not come back:

   ```sh
   qm config 104 | grep '^name: carrel-services$' && qm stop 104 && qm destroy 104 --purge
   ```

## Limits

- A site has one service host. With another one in `service_hosts`, the command stops and names it.
  `--name` with that name puts the new machine in its place.
- The service host is on the first exit node and does not move to another one.

## If it fails

Run the command again after the fix. It goes on where it stopped.

| What you see | Do this |
| --- | --- |
| `guest 104 exists and is not carrel-services` | Give that guest another ID |
| `nested virtualization is off on this node` | Turn on `nested` for `kvm_intel` or `kvm_amd`, and restart the node |
| `MiB of memory free, and the service host takes` | Pass a smaller `--memory`, or free some |
| `this host cannot run services` in the log of `carrel-svcd` | The lines after it name each program or file that is missing. Run the command again |
| `this VM has a new key` | The machine was made again. Run the command that the script prints, then let members upload their variables and registry credentials again |

`carrel-svcd` writes its log on the service host:

```sh
ssh -i /etc/carrel/service_host_key -o UserKnownHostsFile=/etc/carrel/service_host_known_hosts \
  user@10.200.0.20 sudo journalctl -u carrel-svcd -n 20
```

## Related

- [Services that sleep](../use/services.md)
- [Service keys](service-keys.md)
- [Turn a feature on](turn-a-feature-on.md)
