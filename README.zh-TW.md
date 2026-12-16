<!-- 翻譯自 README.md(2026-12-11 版)。只翻 "For AI agents" 以上的章節，英文版更新時一起改。 -->

<div align="center">

<h1>carrel</h1>

<p><strong>描述你需要的機器與連線，拿回 SSH 指令與服務網址。</strong></p>

[![CI](https://img.shields.io/github/actions/workflow/status/zyx-tw/carrel/check.yml?branch=main&style=flat-square&label=CI)](https://github.com/zyx-tw/carrel/actions)
[![Release](https://img.shields.io/github/v/release/zyx-tw/carrel?style=flat-square&sort=semver)](https://github.com/zyx-tw/carrel/releases)
[![MCP](https://img.shields.io/badge/MCP-server-000000?style=flat-square)](https://modelcontextprotocol.io)
[![License](https://img.shields.io/github/license/zyx-tw/carrel?style=flat-square)](LICENSE)

[English](README.md) | **繁體中文** | [简体中文](README.zh-CN.md)

</div>

carrel 是圖書館留給研究生專用的閱覽桌。這是實驗室的版本：每位 WinLab 成員在 Proxmox VE 叢集裡有自己的角落，附配額、私有網路、公開 port 與 `*.<you>.winlab.tw` 網域。成員不用碰 Proxmox。他們的 agent 對一個 MCP 端點說話，用實驗室 Keycloak 帳號登入，其餘交給平台。

```
> "Open a VM on winlab for my SDN homework"
  ⚡ machine_create { name: "sdn-hw", image: "ubuntu-24.04", ssh_keys: ["ssh-ed25519 ..."] }
✓ Ready: 2 vCPU, 2 GiB RAM, 20 GiB disk. SSH and initialization verified.
  ssh sdn-hw.<you>  # after installing the returned SSH config once
```

## 功能

- **開口就開機器**：agent 透過 MCP 建立 VM 與容器，回覆前先確認 SSH 與 cloud-init 都正常。
- **租戶互相隔離**：每位成員有配額、私有網路、公開 port 與 `*.<you>.winlab.tw` 網域。
- **用實驗室帳號登入**：MCP 端點使用實驗室 Keycloak 帳號，成員不用碰 Proxmox。
- **找回遺失的金鑰**：`machine_access_reset` 透過 cloud-init 把你的 SSH 金鑰放回 VM。

## 快速開始

B09 站點在 **https://carrel.winlab.tw/mcp**。在 Claude Code：

```sh
claude mcp add --scope user --transport http carrel https://carrel.winlab.tw/mcp
claude mcp login carrel
```

用 WinLab 帳號登入，再開新的 session。Codex 與其他 client 的設定在成員指南。

## 金鑰全丟了

如果存著的金鑰都登不進 VM，請 agent 對它執行 `machine_access_reset`。它透過 cloud-init 加入你的公鑰(或你用 `ssh_keys` 傳的金鑰)，並重新啟動執行中的 VM。VM 上原有的金鑰會保留，host key 不變。帶有 `command=` 或 `from=` 選項的金鑰會失去這些選項，請手動加回。guest 的 `lock_passwd`、`timezone` 與 `ssh_pwauth` 設定會回到建立時的值。只有 carrel 用 cloud-init 設定的 VM 能重設，而且呼叫時 `confirm` 要等於機器名稱。每次重設都會留下稽核紀錄，但還不會寄信通知擁有者(issue #821)。細節在 `rescue` skill 與 PLAN 第 7.10 節。

## 文件

| 讀者 | 文件 |
|------|------|
| 成員與他們的 agent | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#use-carrel) |
| 管理站點的管理者 | [carrel.zyx.tw/docs](https://carrel.zyx.tw/docs#run-a-site) |
| 修改 carrel 的人 | [docs/developer-guide.md](docs/developer-guide.md) 與 [AGENTS.md](AGENTS.md) |
| 設計與決策 | [PLAN.md](PLAN.md) |

## 其他

給 AI agent 的結構化資訊與開發說明在[英文版](README.md#for-ai-agents)。

## 授權

[MIT](LICENSE)
