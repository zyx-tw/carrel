---
title: Write a plugin
description: Write your first Carrel plugin in Go with the public SDK, test it on your computer, and install it on a test site.
type: task
audience: plugin authors
verified: v0.73.0, 2026-12-16
---

A plugin is a small gRPC program on each node. Carrel lists its operations as tools, checks who may call them
and counts their quota. You change nothing in Carrel itself.

This page builds `notes`: a member keeps one short note on each of their machines. It takes about 10
minutes. [The plugin contract](contract.md) has every rule, and
[the SDK reference](https://pkg.go.dev/github.com/zyx-tw/carrel-plugins/sdk) has every function.

## Before you begin

- Go 1.26 or newer.
- For the last steps: a test site whose nodes [use the agent](../operate/connect-nodes.md), and an admin
  account on it. Never try a new plugin on the site that people use.

## Steps

1. Start a module, and add the SDK:

   ```sh
   mkdir notes && cd notes
   go mod init example.org/notes
   go get github.com/zyx-tw/carrel-plugins/sdk@v0.1.0
   ```

2. Copy [`notes.go`](https://raw.githubusercontent.com/zyx-tw/carrel-plugins/main/examples/notes/notes.go),
   [`main.go`](https://raw.githubusercontent.com/zyx-tw/carrel-plugins/main/examples/notes/main.go) and
   [`notes_test.go`](https://raw.githubusercontent.com/zyx-tw/carrel-plugins/main/examples/notes/notes_test.go)
   from the example. The parts that every plugin has:

   | Part | What it does |
   | --- | --- |
   | `Describe` | Names the plugin and its operations. `notes_set` and `notes_get` come from it |
   | `Probe` | Says whether this node can run it, and if not, why |
   | `StartOperation` | Does the work, once for each idempotency key |
   | `GetOperation` | Answers a key again, after a restart too. `NOT_FOUND` only for a key it never had |
   | `main` | `serve.Listener` takes the socket that systemd passes, and `serve.Serve` answers on it |

   For your own plugin, change the name in `Describe`, in `serve.Listener` and in the check of step 4.

   Each operation has a JSON schema of its parameters in `ParamsSchema`, such as
   `"sides": {"type": "integer", "minimum": 2}` under `properties`.
   A member's operation requires a `machine` parameter. Carrel checks that the member owns that machine, and
   sends its VMID as a string.

   Keep each answer on disk before you return it, so that the same key gets the same answer after a restart.
   A read that answers the same every time, like `notes_get`, need not keep it.

3. Test it. `plugintest` checks the rules that Carrel checks, with no site. From `notes_test.go`, where `set`
   builds one `StartRequest`:

   ```go
   func TestTheProtocol(t *testing.T) {
   	dir := t.TempDir()
   	fresh := func() pluginpb.PluginServer { return newServer(dir) }
   	plugintest.Describe(t, fresh())
   	plugintest.UnknownKey(t, fresh())
   	plugintest.SameKey(t, fresh(), set("k1", "hello"))
   	plugintest.Restart(t, fresh, set("k2", "after a restart"))
   }
   ```

   ```sh
   go test -race ./...
   ```

4. Build the archive: one Linux program named `plugin`, alone in a `.tar.gz`. Then check it the way a node
   does:

   ```sh
   CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.version=0.1.0" -o plugin .
   tar -czf notes.tar.gz plugin
   go run github.com/zyx-tw/carrel-plugins/sdk/cmd/carrel-plugin-check@v0.1.0 \
     -archive notes.tar.gz -name notes -version 0.1.0
   ```

   The check starts the plugin, asks `Describe` and `Probe`, and prints the tools, the archive's SHA-256 and
   an empty `problems` list.

5. Put the archive at an https address, such as a GitHub release of your repository.

6. Write a registry with your plugin in it, and put it at an https address too. Copy
   [`registry.schema.json`](https://raw.githubusercontent.com/zyx-tw/carrel-plugins/main/registry/registry.schema.json)
   beside it: a site reads the schema from the same place, and refuses a registry that breaks it.

   ```json
   {
     "$schema": "./registry.schema.json",
     "plugins": [
       {
         "name": "notes", "description": "Members keep a short note on each machine.", "version": "0.1.0",
         "url": "https://github.com/you/notes/releases/download/v0.1.0/notes.tar.gz",
         "sha256": "<the sha256 from step 4>",
         "network": false, "env_file": false, "pve": [], "settings": []
       }
     ]
   }
   ```

   `pve` lists the Proxmox VE privileges of the plugin's token; `notes` needs none. The archive's file name
   does not matter: a site checks only the `sha256`. Check the registry before you publish it:

   ```sh
   uvx check-jsonschema --schemafile registry.schema.json registry.json
   ```

7. On the test site, set `"plugin_registry"` in `/etc/carrel/site.json` on the first exit node to your
   registry's address. Then ask your agent:

   > Install the notes plugin on Carrel.

## Verify

`plugin_list` shows `notes` as `installed`. Connect your agent again, so that it reads the new tools, and call
one:

> Put the note "backups on Friday" on my machine demo, and read it back.

`notes_get` answers `{"note": "backups on Friday"}`.

## Roll back

Ask for `plugin_delete` of `notes`. Its tools go. Take `plugin_registry` out of the site file to read the
public registry again.

## If it fails

| What you see | Do this |
| --- | --- |
| `plugin_list` shows `failed`, `does not match the registry's sha256` | The archive at the url is another one. Nothing changed on the site |
| `plugin_list` shows `registry_error` | The registry breaks its schema, or the node cannot read it. The error names the field |
| The tools are missing | `catalog_get` with `"detail": "full"` has the reason under `left_out` |
| The plugin does not answer | `journalctl -u carrel-plugin-notes` on the node has its output |

## Publish it

To let every Carrel site install it, open a pull request that adds your entry to
[`registry/registry.json`](https://github.com/zyx-tw/carrel-plugins/blob/main/registry/registry.json):

- The check downloads the archive, compares its SHA-256 and runs `carrel-plugin-check` on it.
- A maintainer reads the `pve` privileges and `network`. The check refuses `VM.PowerMgmt` and privileges
  that change users or permissions.
- A version, once listed, never changes its archive. Publish a fix as a new version.

## Related

- [The plugin contract](contract.md)
- [Install plugins](../operate/install-plugins.md)
- [The protocol spec](https://github.com/zyx-tw/carrel-plugins/blob/main/spec/README.md)
