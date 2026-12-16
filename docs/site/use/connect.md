---
title: Connect your agent
description: Add your site's MCP server to Claude Code, Codex or another client, and sign in.
type: task
audience: members
verified: v0.69.0, 2026-12-16
---

Carrel has one MCP address for everything. After this page, your agent can create machines and
publish services for you, with your rights and your quota.

## Before you begin

- An account on the site. If you have none, ask the person who runs it.
- The site's address. The examples use `https://carrel.example.org`.

## Claude Code

1. Add the server for all your projects:

   ```sh
   claude mcp add --scope user --transport http carrel https://carrel.example.org/mcp
   ```

2. Sign in. This opens your browser:

   ```sh
   claude mcp login carrel
   ```

3. Check the page in your browser. It names the application that asks, and where you return to. Then
   sign in, or allow it when you are signed in already.

The terminal prints `Authenticated with "carrel"`.

> [!TIP]
> On a machine you reach over SSH, add `--no-browser`. The command prints the address. Open it on
> your own computer and sign in. The last page does not load; copy its address and paste it in the
> terminal.

## Codex

1. Add the server. Codex opens the sign-in page at once:

   ```sh
   codex mcp add carrel --url https://carrel.example.org/mcp --oauth-client-registration dcr
   ```

2. If you closed that page, or you are on a machine you reach over SSH, sign in with this:

   ```sh
   codex mcp login carrel --oauth-client-registration dcr --no-browser
   ```

   It prints the address to open, and asks for the address you come back to.

## Another client

Give it the address `https://carrel.example.org/mcp`. The client needs the Streamable HTTP transport
and OAuth. It finds the sign-in by itself, and registers itself.

A client that runs on someone else's server comes back to an address of its own after the sign-in.
The site's admin allows that address first, in `hosted_redirects`.

## Verify

`claude mcp list` shows `✔ Connected` beside the server. `codex mcp list` shows `OAuth` in the `Auth`
column.

Then ask your agent: "Run whoami on Carrel." The answer has your username, your tenant and what is left of
your quota.

## Roll back

Remove the server from the client:

```sh
claude mcp remove --scope user carrel
codex mcp remove carrel
```

The other client and your machines are not changed.

When you lost the computer, removing it there is not possible. Tell your site's admin, and end the
application's access in the account page of your identity provider if your site uses one.

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `! Needs authentication` in `claude mcp list` | The server is there, but the sign-in did not finish | Run `claude mcp login carrel` again |
| `Not logged in` in `codex mcp list` | The same, in Codex | Run step 2 of Codex |

## Limits

- An access token works for a few minutes, and the client renews it by itself.
- When you leave the group that lets you sign in, renewal stops.

## Related

- [Create a machine](create-a-machine.md)
- [How Carrel works](../concepts/how-carrel-works.md)
- [Tools](../reference/tools.md)
