---
title: Tools
description: Every MCP tool of a site, with a link to its arguments and limits.
type: reference
audience: members
---

An agent calls these tools at `https://<your site>/mcp`. A script can call the same tools with
`POST /v1/tools/<name>`: see [HTTP addresses](http.md).

- A member sees the first 5 groups. An admin also sees the last one.
- `?toolsets=core,network` at the end of the MCP address lists only those groups. Every tool stays
  callable by its name.
- A site can lack a feature. Its tools then answer `unsupported`, and `catalog_get` gives the reason.
- Plugins add tools of their own, such as `snapshot_create`, `backup_enable` and `hpc_job-submit`. They
  are in the tool list of a site that has the plugin, and not on this page.

This list comes from the code of {{version}}.

{{tool-index}}
