---
title: Install a stack
description: Ask for a whole set of services in one sentence, such as a website with its database and its address, and remove it the same way.
type: task
audience: members
verified: v0.82.0, 2026-12-19
---

A stack is a set of machines, a database, an app and an address that work together. Your agent installs
it with the `stacks` skill: it reads the stack's declaration, checks the site and your quota, shows you
the plan and then makes each part. Every machine of the stack carries the label `stack: <name>`.

## Before you begin

- [Connect your agent](connect.md), with a [saved key](saved-keys.md). The agent runs one install line
  over SSH.
- Room in your quota for the stack's machines. The guestbook needs 2 machines, 2 GiB of memory and
  40 GiB of disk.

## Steps

1. Ask your agent:

   > Install the guestbook stack on Carrel.

   It asks for anything it needs, then shows the machines, the address and the quota left.

2. Say yes. After about 3 minutes, the agent gives you the address, such as
   `https://guestbook.<tenant>.<domain>`.

## Verify

Open the address. The page shows a form; a message you sign stays after a reload.

> Show the machines of the stack guestbook on Carrel.

The agent calls `machine_list` with the label: `guestbook-web` and `guestbook-db`.

## Change it

> Move the guestbook to the address book on Carrel.

The agent adds the new address, checks it, then removes the old one. To change the program, push to
its repository: the app deploys every push.

## Delete the stack

> Remove the stack guestbook on Carrel.

The agent lists the machines and asks about the database machine on its own, because it holds your
data. It then deletes each machine with its name as confirmation. A machine's address and app go with it.

## Write your own

A declaration is JSON: `asks` (values to ask, with defaults), `needs` (site features), `calls` (tool
calls in order) and `check`. Give it to your agent with "install this stack". The `stacks` skill has the
rules and the guestbook as a full example.

This is a draft of an AI platform, not yet run. Its repositories do not exist yet, and Carrel does not
attach GPUs yet, so the agent stops at the speech machine and says why.

```json
{
  "asks": { "name": "ai", "sub": "ai", "gpu": "RTX 3080" },
  "needs": { "features": ["domains"], "gpus": ["{gpu}"] },
  "calls": [
    ["machine_create", { "name": "{name}-db", "database": { "name": "rag" },
      "packages": ["postgresql-17-pgvector"], "labels": { "stack": "{name}" } }],
    ["deployment_apply", {
      "machines": [
        { "name": "{name}-gw", "size": "small", "labels": { "stack": "{name}" } },
        { "name": "{name}-rag", "size": "small", "labels": { "stack": "{name}" } }],
      "access": [{ "machine": "{name}-db", "network_access": "restricted", "confirm": "{name}-db" }],
      "connections": [{ "from": "{name}-rag", "to": "{name}-db", "port": 5432 }],
      "publications": [
        { "machine": "{name}-gw", "protocol": "https", "port": 4000, "sub": "{sub}-api" },
        { "machine": "{name}-rag", "protocol": "https", "port": 8080, "sub": "{sub}" }] }],
    ["machine_create", { "name": "{name}-speech", "gpu": { "model": "{gpu}" },
      "labels": { "stack": "{name}" } }],
    ["database_access_update", { "machine": "{name}-db",
      "grant": [{ "machine": "{name}-rag", "role": "app" }] }],
    ["app_create", { "machine": "{name}-gw", "name": "{name}-gw", "mode": "pull",
      "repo": "https://github.com/zyx-tw/carrel-ai-gateway.git", "port": 4000, "start": "./start.sh" }],
    ["app_create", { "machine": "{name}-rag", "name": "{name}-rag", "mode": "pull",
      "repo": "https://github.com/zyx-tw/carrel-ai-rag.git", "port": 8080, "start": "./start.sh" }],
    ["app_create", { "machine": "{name}-speech", "name": "{name}-speech", "mode": "pull",
      "repo": "https://github.com/zyx-tw/carrel-ai-speech.git", "port": 9000, "start": "./start.sh" }]
  ],
  "check": "the gateway lists its models at https://{sub}-api.<tenant>.<domain>/v1/models"
}
```

## If it fails

| What you see | Do this |
| --- | --- |
| `quota_exceeded` in the preview | Ask for more with `request_create`, kind `quota`, or install with smaller machines |
| `unsupported` with a feature | The site lacks it; the error names the sites that have it |
| `Use network_access=restricted on the destination` | The declaration misses the `access` entry for its database |
| `database not ready` on the page | Wait a minute: the web machine has not received its database file yet |
| A call failed halfway | Ask the agent to continue from that call. Do not install again: the names exist |

## Related

- [Run a PostgreSQL database](databases.md)
- [Deploy an app from a repository](deploy-an-app.md)
- [Publish a web service](publish-a-web-service.md)
