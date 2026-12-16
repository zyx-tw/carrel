---
title: Network and SSH problems
description: What to do when a machine does not answer, refuses your key, or cannot reach something.
type: troubleshooting
audience: members
verified: v0.73.0, 2026-12-16
---

Start with what Carrel sees. Ask your agent:

> Show my machine demo on Carrel.

`machine_get` looks at the machine now. `power_state` says if it runs, `ssh_ready` if SSH answers, and `ssh` is the
exact command to log in.

## `Connection timed out`

- **Cause**: the machine is stopped, or the port in your command belongs to no machine.
- **Fix**: if `power_state` is `stopped`, start it. Otherwise copy the command from `ssh` again: a machine that was
  made again can have another port.
- **Verify**: `ssh_ready` is `true`.

## `Connection refused`

- **Cause**: the machine runs, and its SSH server does not. `ssh_ready` is `false`.
- **Fix**: just after a start, wait a minute. Otherwise open the [console](../use/saved-keys.md) and run
  `systemctl status ssh`.
- **Verify**: `ssh_ready` is `true`.

## `Permission denied (publickey)`

- **Cause**: the machine does not have your key, or the user name is wrong. A VM takes `user`, and a container
  takes `root`.
- **Fix**: use the whole command from `ssh`. Add `-i <file>` if your key has a name of its own. When no key works,
  [get back in](../use/saved-keys.md).
- **Verify**: you get a shell.

## `REMOTE HOST IDENTIFICATION HAS CHANGED`

- **Cause**: a new machine has the port of one that you deleted. Your computer remembers the old one.
- **Fix**: if you did make the machine again, remove the old key. Your port is in the message:

  ```sh
  ssh-keygen -R '[carrel.example.org]:20011'
  ```

  If nobody made it again, stop and tell an admin.
- **Verify**: SSH asks about the new key once, and then logs in.

## A machine cannot reach another machine

- **Cause**: machines of one tenant reach each other. Machines of another tenant, the site's nodes and its private
  networks are closed.
- **Fix**: connect two tenants with a [peer](../use/networks.md). For a machine that takes only some connections,
  look at `network_access` in `machine_get`.
- **Verify**: from the first machine, `timeout 5 bash -c '</dev/tcp/10.200.1.11/22' && echo open` prints `open`.

## A machine cannot send mail

- **Cause**: port 25 to the internet is closed on every machine.
- **Fix**: send through your mail provider on port 587 with a sign-in.
- **Verify**: `timeout 5 bash -c '</dev/tcp/smtp.example.org/587' && echo open` prints `open`.

## A name or a port does not answer

[Publish a web service](../use/publish-a-web-service.md) and [Open a port](../use/open-a-port.md) have their own
messages. Most often, the program listens only on `127.0.0.1`: let it listen on `0.0.0.0`.
