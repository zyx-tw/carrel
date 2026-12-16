---
title: Write a plugin
description: Add tools of your own to Carrel with a small program that runs on each node, and try it on a test site.
type: task
audience: site admins
verified: v0.73.0, 2026-12-16
---

A plugin is a small gRPC program. Carrel lists its operations as tools, checks who may call them, counts them
against the quota, and passes each call to the plugin on the machine's node. You change nothing in Carrel itself.

This page takes the example plugin `tag` from its source to a tool that a member can call. Then you change it into
your own. [The plugin contract](contract.md) has every rule.

## Before you begin

- Go, and a checkout of [the repository](https://github.com/zyx-tw/carrel).
- A test site whose nodes [use the agent](../operate/connect-nodes.md). Never try a new plugin on the site that
  people use.
- An https address where your workstation can download the finished archive.

## Steps

1. Read the example in `plugins/tag`. It lets members put a Proxmox VE tag on a machine:

   | File | What it has |
   | --- | --- |
   | `tag.go` | `Describe`, which names the tools, and what each tool does |
   | `state.go` | The runs on disk, so that a restart loses nothing |
   | `pve.go` | A client for the Proxmox VE API |
   | `cmd/plugin/main.go` | The program: it answers on the socket that systemd gives it |
   | `tag_test.go` | A fake Proxmox VE, and the cases that every plugin has to pass |

   To start your own, copy the directory and change the names in `Describe`.

2. Run the tests. The second command asks Carrel itself whether it accepts what `Describe` says:

   ```sh
   go test -race ./plugins/tag/
   go test -run TagPlugin ./internal/carrel/
   ```

3. Build the archive. It is a `.tar.gz` with one program named `plugin` at its top:

   ```sh
   CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=0.1.0" -o plugin ./plugins/tag/cmd/plugin
   tar -czf tag.tar.gz plugin
   sha256sum tag.tar.gz
   ```

4. Try it without a site. Start the plugin, and ask the agent's program whether it answers:

   ```sh
   mkdir -m 700 ~/plug-run ~/plug-state
   STATE_DIRECTORY=~/plug-state ./plugin -socket ~/plug-run/tag.sock &
   go run ./cmd/carrel-agent -check-plugin tag -plugin-dir ~/plug-run
   ```

   The last command prints nothing when the plugin answers. The plugin itself warns that it has no token yet.

5. On each node of the test site, give the plugin its token. For `tag`, copy
   `scripts/configure-snapshot-plugin.py` to `configure-tag-plugin.py`, and change the names and the rights in it:
   `VM.Audit` and `VM.Config.Options`. Then run it as root:

   ```sh
   python3 configure-tag-plugin.py
   ```

   It writes `/etc/carrel/plugins/tag.env`, which only root can read.

6. Put the archive at its address, and add the plugin to `plugins` in the site file:

   ```json
   {
     "name": "tag", "version": "0.1.0", "network": true, "env_file": true,
     "url": "https://files.example.org/tag.tar.gz",
     "sha256": "<the checksum from step 3>"
   }
   ```

   `network` lets it call the Proxmox VE API. Without it, the plugin has no network at all.

7. [Apply the site file](../operate/turn-a-feature-on.md#steps).

## Verify

Connect your agent again, so that it reads the new list of tools. Then call one:

> Put the tag web on my machine demo on Carrel.

`tag_add` answers with `"delta": {"tags": 1}`, the machine has the tag in Proxmox VE, and `quota_get` counts it.

## Roll back

Take the plugin out of the site file and apply it. The tools are gone. On each node,
`python3 configure-tag-plugin.py --remove` deletes the token.

## If it fails

| What you see | Do this |
| --- | --- |
| `does not match its sha256 in the site file` | The archive at the address is another one. Nothing changed on the site |
| The tools are missing | `catalog_get` with `"detail": "full"` has the reason under `left_out` |
| The deploy says that the plugin does not answer | `journalctl -u carrel-plugin-tag` on the node has its output |

## Before you publish it

- `Describe` uses no network and no files.
- `Probe` names each right that the token lacks, and the script that gives it.
- A key that the plugin knows gets the same answer again, before any other check.
- The run is on disk before the plugin changes anything.
- The token has only the rights that the operations need, and never `VM.PowerMgmt`.
- The tests restart the plugin in the middle of its work, and lose an answer of Proxmox VE.

## Related

- [The plugin contract](contract.md)
- [Install plugins](../operate/install-plugins.md)
- [`plugin.proto`](https://github.com/zyx-tw/carrel/blob/main/proto/plugin/v1/plugin.proto)
