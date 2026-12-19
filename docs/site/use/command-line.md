---
title: Use the command line
description: Run every Carrel tool from a terminal or a script with carrelctl.
type: task
audience: members
verified: v0.71.0, 2026-12-16
---

`carrelctl` is one program that runs the same tools as your agent and the web pages. Use it in a
script, in a CI job, or when you prefer a terminal. It makes its commands from what your site offers,
so a new tool on the site is a new command at once.

## Before you begin

- An account on a site, and the site's address.
- Linux or macOS. On Windows, download `carrelctl-windows-amd64.exe` from the
  [releases](https://github.com/zyx-tw/carrel-dist/releases) and skip step 1.

## Steps

1. Install it in `~/.local/bin`:

   ```sh
   curl -fsSL https://github.com/zyx-tw/carrel-dist/releases/download/{{version}}/install-cli.sh | sh
   ```

2. Sign in. Your browser opens the site's sign-in page:

   ```sh
   carrelctl login https://carrel.example.org
   ```

   Over SSH, add `--no-browser` and open the printed address on your own computer. The last page
   does not load: copy its address and paste it in the terminal.

3. Find a tool, and read what it takes:

   ```sh
   carrelctl tools port
   carrelctl machine_create --help
   ```

4. Run it by its name:

   ```sh
   carrelctl machine_create --name web --cpu 2 --memory_mb 2048
   carrelctl machine_power --machine web --action reboot
   ```

   A command waits until the work ends. Ctrl-C stops the waiting, not the work.

## Verify

```sh
carrelctl machine_list
```

It prints your machines as a table.

## Use it in a script

- Add `--json` for the whole result.
- An argument that is a list or an object takes JSON. You can also give every argument as one
  object: `carrelctl machine_get '{"machine":"web"}'`.
- The exit status is 0 when it worked, 1 when Carrel refused or the work failed, and 2 when the
  command was wrong or the site did not answer.

## Complete names with Tab

Add this to `~/.zshrc`, or the same with `bash` to `~/.bashrc`:

```sh
eval "$(carrelctl completion zsh)"
```

## Roll back

```sh
carrelctl logout
rm ~/.local/bin/carrelctl
```

`logout` ends the sign-in on the site too.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `carrelctl: command not found` | `~/.local/bin` is not in your `PATH` | Add it, as the installer says |
| A message with an `error_id` | Carrel refused, or the work failed | Do what the message says, or give the id to your admin |
| It asks you to sign in again | The sign-in ended | Run `carrelctl login` with the site's address |

## Limits

- The sign-in is kept in a file that only you can read. Anyone who can read it can act as you.
- With more than one site, `carrelctl sites` lists them, and `carrelctl sites <address>` chooses one.

## Related

- [Every tool](../reference/tools.md)
- [The HTTP routes](../reference/http.md)
- [Connect your agent](connect.md)
