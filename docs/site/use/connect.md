---
title: Connect your agent
description: Add your site's MCP server to Claude Code, Codex or another client, and sign in.
type: task
audience: members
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

3. Check the name of the application on the page, and allow it.

4. Start a new session, so it loads the tools.

## Codex

1. Add the server:

   ```sh
   codex mcp add carrel --url https://carrel.example.org/mcp --oauth-client-registration dcr
   ```

2. Sign in:

   ```sh
   codex mcp login carrel --oauth-client-registration dcr
   ```

## Another client

Give it the address `https://carrel.example.org/mcp`. The client needs the Streamable HTTP transport
and OAuth. It finds the sign-in by itself, and registers itself.

A client that runs on someone else's server comes back to an address of its own after the sign-in.
The site's admin allows that address first, in `hosted_redirects`.

## Verify

Ask your agent: "Run whoami on Carrel." The answer has your username, your tenant and what is left of
your quota.

## Roll back

Remove the server from the client:

```sh
claude mcp remove --scope user carrel
```

Then end the application's access in the account page of your identity provider. Signing out of the
browser alone does not end it.

## Limits

- An access token works for a few minutes, and the client renews it by itself.
- When you leave the group that lets you sign in, renewal stops.

## Related

- [Create a machine](create-a-machine.md)
- [How Carrel works](../concepts/how-carrel-works.md)
- [Tools](../reference/tools.md)
