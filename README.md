<div align="center">

<h1>carrel</h1>

<p><strong>Describe the machines and connections you need. Get SSH commands and service URLs back.</strong></p>

[![CI](https://img.shields.io/github/actions/workflow/status/zyx-tw/carrel/check.yml?branch=main&style=flat-square&label=CI)](https://github.com/zyx-tw/carrel/actions)
[![Release](https://img.shields.io/github/v/release/zyx-tw/carrel?style=flat-square&sort=semver)](https://github.com/zyx-tw/carrel/releases)
[![MCP](https://img.shields.io/badge/MCP-server-000000?style=flat-square)](https://modelcontextprotocol.io)
[![License](https://img.shields.io/github/license/zyx-tw/carrel?style=flat-square)](LICENSE)

**English** | [繁體中文](README.zh-TW.md) | [简体中文](README.zh-CN.md)

</div>

A carrel is the desk a library sets aside for one graduate student. This is the lab's version: every
WinLab member gets their own corner of a Proxmox VE cluster, with a quota, a private network, public
ports and `*.<you>.winlab.tw` domains. Members never touch Proxmox. Their agent talks to one MCP
endpoint, signs in with the lab Keycloak account, and the platform does the rest.

```
> "Open a VM on winlab for my SDN homework"
  ⚡ machine_create { name: "sdn-hw", image: "ubuntu-24.04", ssh_keys: ["ssh-ed25519 ..."] }
✓ Ready: 2 vCPU, 2 GiB RAM, 20 GiB disk. SSH and initialization verified.
  ssh sdn-hw.<you>  # after installing the returned SSH config once
```

## Features

- **Open machines by asking**: an agent creates VMs and containers over MCP, with SSH and cloud-init checked before it answers.
- **Keep tenants apart**: each member gets a quota, a private network, public ports and `*.<you>.winlab.tw` domains.
- **Sign in with the lab account**: the MCP endpoint uses the lab Keycloak account, so members never touch Proxmox.
- **Recover lost keys**: `machine_access_reset` puts your SSH keys back on a VM through cloud-init.

## Quick start

The B09 site runs at **https://carrel.winlab.tw/mcp**. In Claude Code:

```sh
claude mcp add --scope user --transport http carrel https://carrel.winlab.tw/mcp
claude mcp login carrel
```

Sign in with your WinLab account, then start a new session. Codex and other clients are in the
member guide.

## Lost every key

If no saved key logs in to a VM, ask the agent to run `machine_access_reset` for it. It adds your
public key (or the keys you pass as `ssh_keys`) through cloud-init and restarts a running VM; keys
already on the VM stay and the host key does not change. A key that had `command=` or `from=` options comes back without them, so re-add them by hand, and the guest's `lock_passwd`, `timezone` and `ssh_pwauth` settings return to their creation values. Only a VM that carrel configures through
cloud-init can be reset, and the call needs `confirm` equal to the machine name. Every reset is
audited; the owner is not emailed yet (issue #821). Details are in the `rescue` skill and PLAN
section 7.10.

## Documentation

| Reader | Document |
|---|---|
| Members and their agents | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#use-carrel) |
| Admins who run a site | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#run-a-site) |
| People changing carrel | [docs/developer-guide.md](docs/developer-guide.md) and [AGENTS.md](AGENTS.md) |
| Design and decisions | [PLAN.md](PLAN.md) |

## For AI agents

Facts for coding agents and LLM tools. The rules for changing the code are in [AGENTS.md](AGENTS.md), and the design is in [PLAN.md](PLAN.md).

- **Summary**: Go control plane that turns a Proxmox VE cluster into per-member tenants, with an MCP server for agents.
- **Type**: service
- **Interfaces**: MCP `https://carrel.winlab.tw/mcp` (streamable HTTP, OAuth), binaries `carrel`, `carrel-deployd`, `carrel-fetch` and `carrel-svcd`
- **Install**: `CGO_ENABLED=0 go build -trimpath -o dist/carrel ./cmd/carrel`
- **Run**: a site host runs `carrel` with its config, as [Minimal install](https://carrel.zyx.tw/docs/install/minimal-install) shows
- **Verify**: `go test ./... -count=1`
- **Config**: one JSON config per site (`-config`). The operator handbook lists its keys.
- **Secrets**: the site's keys, tokens and database, on the site host. Never in the repo.
- **Limits**: one Proxmox VE cluster per site. A release does not deploy: operators upgrade each site.

## Development

```sh
git clone https://github.com/zyx-tw/carrel && cd carrel
go vet ./... && go test ./... -count=1
uv sync --locked && uv run pytest -q
```

CI runs gofmt, go vet, the Go tests with the race detector, ruff, pytest and the builds.

## License

[MIT](LICENSE)
