---
title: Turn the SSH jump host on
description: Let people reach every machine through one SSH address, so that a machine needs no public port of its own.
type: task
audience: site admins
verified: v0.73.3, 2026-12-17
---

The jump host is container 102. It passes SSH connections on to the machines that a key may open, and gives nobody a
shell. A site without a public address needs it. On other sites, it lets a tenant have more machines than public ports.

A [USB stick](../install/usb-stick.md) turns it on by itself.

## Before you begin

- Root on the first exit node, with a release unpacked there, and a workstation for `deploy-go.py`: see
  [Turn a feature on](turn-a-feature-on.md#before-you-begin).
- The admin key that you gave to `install.sh`, as `admin.pub`.

## Steps

1. On the first exit node, add this to `/etc/carrel/site.json`, and to [`config.json`](change-the-configuration.md) in
   container 100:

   ```json
   "ssh_jump": true
   ```

2. Make the container, then open the firewall for it:

   ```sh
   python3 scripts/bootstrap-platform.py --admin-key admin.pub
   python3 scripts/bootstrap-platform.py --firewall
   ```

3. Deploy the release that the site runs, from your workstation:

   ```sh
   python3 scripts/deploy-go.py --host root@pve1 --release {{version}}
   ```

   This gives the jump host its token, and writes `jump_access_token_file` into `config.json`.

When many people come from one address, such as a campus network, put it into `jump_exempt_sources` of the
[site file](../reference/site-file.md). Otherwise one person with a wrong key can lock the others out for a short time.

## Verify

Ask the control plane from the jump host:

```sh
pct exec 102 -- runuser -u nobody -- python3 /usr/local/lib/carrel/jump-access.py --check; echo $?
```

It prints `0`. Then log in to a machine. `machine_get` with `"detail": "full"` has the line under `ssh_jump`:

```sh
ssh -J jump@carrel.example.org user@10.200.1.10
```

With the [CA of your site](ssh-access.md#accept-certificates), the line is under `ssh_jump_certificate`, and the user is
`ca`.

## Who gets through

| What a person offers | It opens |
| --- | --- |
| A key that is saved in the tenant, to `jump` | Every machine of the tenant |
| A key that only a machine has, because it was in the request, to `jump` | That machine |
| A certificate of your CA, to `ca` | The machines that accept the certificate. They were made after you set the CA |

The jump host asks the control plane at each login. It keeps each good answer for 30 minutes, and uses it only while the
control plane is down. People who did not log in during that time cannot get in until it is back.

## Roll back

Take `ssh_jump` out of both files, restart Carrel, and stop the container:

```sh
pct exec 100 -- systemctl restart carrel
python3 scripts/bootstrap-platform.py --firewall
pct stop 102
pct set 102 --onboot 0
carrel tool reconcile_run '{}'
```

The last command closes port 22 of the public address. Without it, the port closes at the next regular pass.

A site without a public address cannot turn it off: Carrel would not start.

## If it fails

| What you see | Do this |
| --- | --- |
| `no usable answer from http://10.200.0.3:8080/internal/jump-access` | Carrel is down, or `jump_access_token_file` is not in its `config.json`. Put back `"jump_access_token_file": "/etc/carrel/jump-access-token"` and restart Carrel |
| `The jump host (CT 102) got no answer from the control plane's /internal/jump-access` in a deploy | The same. The deploy stopped before it changed anything |
| `Permission denied (publickey)` | The key is not saved in a tenant. Save it with `ssh_key_create` |
| `stdio forwarding failed` | The key or the certificate does not open this machine |

## Related

- [SSH access for members](ssh-access.md)
- [Saved keys](../use/saved-keys.md)
