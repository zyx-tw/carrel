---
name: stacks
description: Use when a member wants a whole set of services at once from one sentence (組合包, stack, 架一整套, 一鍵安裝, guestbook, 留言板, AI 平台): read a stack declaration, check the site, preview, then install it with the existing tools; also to change or remove an installed stack.
version: 1.0.1
requires_tools: [catalog_get, deployment_plan, deployment_apply, operation_get, machine_create, database_access_update, app_create, app_get, machine_list, machine_get, machine_labels_update, machine_update, machine_delete, domain_list, domain_create, domain_delete]
verified:
---

# Stacks: install a whole set of services from one declaration

A stack is a list of tool calls that together make one working service, such as a website with its
database and its HTTPS name. Carrel has no stack object: you make the calls, and a label on every
machine (`stack: <name>`) is what ties the parts together afterwards.

## The declaration

A declaration is JSON with 4 keys. Take it from the end of this skill, or from the member.

- `asks`: the values to ask the member, each with its default. `name` is always there: it names the
  install and prefixes every machine, so one tenant can hold 2 installs. Keep it at most 12 characters.
- `needs`: what the site must offer, checked before anything is made.
- `calls`: the tool calls, in order, each `[tool, arguments]`. Replace every `{key}` with the answer to
  that ask. Add `"labels": {"stack": "{name}"}` to every machine the calls make.
- `check`: how to see that it works.

## Install

1. Ask only the `asks` the member did not answer already. A sentence like "install the guestbook" is
   enough: use the defaults and say which you used.
2. Check `needs` with `catalog_get`: each feature must be under `sites[].features.available` of the
   site you will use. If one is missing, stop and tell the member the reason `catalog_get` gives.
3. Preview the `deployment_apply` call with `deployment_plan`. Leave out of the preview the `access`
   and `connections` entries that name a machine an earlier call makes: it does not exist yet. Tell
   the member, in a few lines, the machines, the URL and `quota_after.remaining`. When it fails with `quota_exceeded`,
   say which dimension and offer `request_create` with kind `quota` or a smaller `size`; do not make anything.
4. A request to install is the authorization: make the calls in order. Wait for each operation to
   succeed before the next (`operation_get` while it says `running`).
5. `app_create` returns an `install` line and an `agent_token`. Run the line on the app's machine over
   SSH with the token on its standard input, as its `next_steps` say. Never show the token.
6. Do the `check`. The first release takes about a minute after the install line; `app_get` shows it
   `live`. Give the member the URL.

If a call fails, stop there, tell the member what failed and what is already made, and fix that step
before going on. Do not start the stack again from the first call: the names exist now.

## Change

1. List the parts: `machine_list` with `labels: {"stack": "<name>"}`, and `domain_list`.
2. Change only what differs:
   - A new address: `domain_create` with the web machine and its port and the new `sub`, check it
     answers, then `domain_delete` the old one.
   - A bigger machine: `machine_update`. Shrinking CPU or memory needs the machine stopped first; a disk
     only grows.
   - The program itself: push to the app's repository. The app deploys every push.
3. Anything else (another image, other packages, another database name) means a new machine. Tell
   the member and ask before you replace one.

## Remove

1. List the machines with `machine_list` and `labels: {"stack": "<name>"}`, and show the member the list.
2. Ask about the data separately. A database machine (one with `database` in `machine_get`) holds
   the member's data: delete it only when they say so for that machine. Otherwise remove its label
   with `machine_labels_update` and tell them it stays and still counts against quota.
3. `machine_delete` each machine with `confirm` set to its name. Deleting a machine also removes its
   domains, ports and app.

## Stacks

### guestbook

A one-page guestbook: 1 web machine, 1 PostgreSQL machine, 1 HTTPS name. The app is
[zyx-tw/carrel-guestbook](https://github.com/zyx-tw/carrel-guestbook).

```json
{
  "asks": { "name": "guestbook", "sub": "guestbook" },
  "needs": { "features": ["domains"] },
  "calls": [
    ["machine_create", { "name": "{name}-db", "database": { "name": "app" },
      "labels": { "stack": "{name}" } }],
    ["deployment_apply", {
      "machines": [{ "name": "{name}-web", "packages": ["python3-psycopg"],
        "labels": { "stack": "{name}" } }],
      "access": [{ "machine": "{name}-db", "network_access": "restricted", "confirm": "{name}-db" }],
      "connections": [{ "from": "{name}-web", "to": "{name}-db", "port": 5432 }],
      "publications": [{ "machine": "{name}-web", "protocol": "https", "port": 8080, "sub": "{sub}" }] }],
    ["database_access_update", { "machine": "{name}-db",
      "grant": [{ "machine": "{name}-web", "role": "app" }] }],
    ["app_create", { "machine": "{name}-web", "name": "{name}", "mode": "pull",
      "repo": "https://github.com/zyx-tw/carrel-guestbook.git", "port": 8080,
      "start": "python3 app.py" }]
  ],
  "check": "GET the publication's url answers 200 with a page titled Guestbook"
}
```

- The app reads `~/database-{name}-db-app.env`, which `database_access_update` writes on the web
  machine within a minute. Until then the page answers 503, which is not a failure.
