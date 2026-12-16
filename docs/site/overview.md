---
title: Carrel documentation
description: Carrel turns Proxmox VE hosts into a platform where people and their agents create machines, names and apps through one MCP server.
type: overview
---

You ask your agent for a machine. It calls Carrel, and you get an SSH command back. Every person has
a quota, a private network and their own names, and nobody needs an account on Proxmox VE.

## Use Carrel

For people with an account on a site, and their agents.

- [Connect your agent](use/connect.md): add the MCP server and sign in.
- [Create a machine](use/create-a-machine.md): from a request to a working SSH login.
- [Publish a web service](use/publish-a-web-service.md): an `https` address for a program on your machine.
- [Open a port](use/open-a-port.md): let people outside reach a program on your machine.
- [How requests work](concepts/how-requests-work.md): what an answer means, and what your quota counts.

## Run a site

For the person with root on the Proxmox VE hosts.

- [Minimal install](install/minimal-install.md): 1 host becomes a site.
- [Install from a USB stick](install/usb-stick.md): a blank machine becomes a site.
- [Carrel accounts](operate/carrel-accounts.md): invite people and stop an account.
- [Change the configuration](operate/change-the-configuration.md): edit, check and apply `config.json`.
- [Themes](operate/themes.md): your lab's name, logo, colors and fonts on the pages.
- [Upgrade and roll back](operate/upgrade.md): move to another release.

## Look something up

- [Tools](reference/tools.md): every MCP tool, with its arguments and limits.
- [config.json](reference/config.md): every key, with its type and default.
- [HTTP addresses](reference/http.md): what answers without MCP.
- [Configuration errors](troubleshooting/configuration.md): what each message means and how to fix it.

## For agents

Add `.md` to the address of any page to get its Markdown, or send `Accept: text/markdown`.
[/docs/llms.txt](/docs/llms.txt) lists every page, and `/docs/search?q=<words>` with
`Accept: application/json` searches them.
