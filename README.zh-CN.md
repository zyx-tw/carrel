<!-- 翻译自 README.md(2026-12-11 版)。只翻 "For AI agents" 以上的章节，英文版更新时一起改。 -->

<div align="center">

<h1>carrel</h1>

<p><strong>描述你需要的机器与连接，拿回 SSH 指令与服务网址。</strong></p>

[![CI](https://img.shields.io/github/actions/workflow/status/zyx-tw/carrel/check.yml?branch=main&style=flat-square&label=CI)](https://github.com/zyx-tw/carrel/actions)
[![Release](https://img.shields.io/github/v/release/zyx-tw/carrel?style=flat-square&sort=semver)](https://github.com/zyx-tw/carrel/releases)
[![MCP](https://img.shields.io/badge/MCP-server-000000?style=flat-square)](https://modelcontextprotocol.io)
[![License](https://img.shields.io/github/license/zyx-tw/carrel?style=flat-square)](LICENSE)

[English](README.md) | [繁體中文](README.zh-TW.md) | **简体中文**

</div>

carrel 是图书馆留给研究生专用的阅览桌。这是实验室的版本：每位 WinLab 成员在 Proxmox VE 集群里有自己的角落，附配额、私有网络、公开 port 与 `*.<you>.winlab.tw` 网域。成员不用碰 Proxmox。他们的 agent 对一个 MCP 端点说话，用实验室 Keycloak 帐号登录，其余交给平台。

```
> "Open a VM on winlab for my SDN homework"
  ⚡ machine_create { name: "sdn-hw", image: "ubuntu-24.04", ssh_keys: ["ssh-ed25519 ..."] }
✓ Ready: 2 vCPU, 2 GiB RAM, 20 GiB disk. SSH and initialization verified.
  ssh sdn-hw.<you>  # after installing the returned SSH config once
```

## 功能

- **开口就开机器**：agent 透过 MCP 创建 VM 与容器，回复前先确认 SSH 与 cloud-init 都正常。
- **租户互相隔离**：每位成员有配额、私有网络、公开 port 与 `*.<you>.winlab.tw` 网域。
- **用实验室帐号登录**：MCP 端点使用实验室 Keycloak 帐号，成员不用碰 Proxmox。
- **找回遗失的密钥**：`machine_access_reset` 透过 cloud-init 把你的 SSH 密钥放回 VM。

## 快速开始

B09 站点在 **https://carrel.winlab.tw/mcp**。在 Claude Code：

```sh
claude mcp add --scope user --transport http carrel https://carrel.winlab.tw/mcp
claude mcp login carrel
```

用 WinLab 帐号登录，再开新的 session。Codex 与其他 client 的设置在成员指南。

## 密钥全丢了

如果存着的密钥都登不进 VM，请 agent 对它运行 `machine_access_reset`。它透过 cloud-init 加入你的公钥(或你用 `ssh_keys` 传的密钥)，并重新启动运行中的 VM。VM 上原有的密钥会保留，host key 不变。带有 `command=` 或 `from=` 选项的密钥会失去这些选项，请手动加回。guest 的 `lock_passwd`、`timezone` 与 `ssh_pwauth` 设置会回到创建时的值。只有 carrel 用 cloud-init 设置的 VM 能重设，而且调用时 `confirm` 要等于机器名称。每次重设都会留下审核纪录，但还不会寄信通知拥有者(issue #821)。细节在 `rescue` skill 与 PLAN 第 7.10 节。

## 文档

| 读者 | 文档 |
|------|------|
| 成员与他们的 agent | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#use-carrel) |
| 管理站点的管理者 | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#run-a-site) |
| 修改 carrel 的人 | [docs/developer-guide.md](docs/developer-guide.md) 与 [AGENTS.md](AGENTS.md) |
| 设计与决策 | [PLAN.md](PLAN.md) |

## 其他

给 AI agent 的结构化信息与开发说明在[英文版](README.md#for-ai-agents)。

## 授权

[MIT](LICENSE)
