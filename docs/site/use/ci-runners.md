---
title: Run CI jobs on your machine
description: Make one of your machines a self-hosted GitHub Actions or GitLab runner, so jobs build there with its tools and quota.
type: task
audience: members
verified: v0.81.0, 2026-12-19
---

Hosted CI runners are small and start from nothing each time. A runner on your own machine keeps its tools
and caches, and reaches your other machines. Carrel installs it; the token goes from your computer to the
machine and never through Carrel.

## Before you begin

- [A machine](create-a-machine.md) you reach with SSH from your computer.
- A private repository, and `gh` (or `glab`) signed in on your computer, with admin rights on the
  repository.

> [!WARNING]
> On a public repository, a pull request from any fork could run code on your machine. Carrel refuses one
> unless you restrict fork pull request workflows in its settings, then pass `allow_public`.

## Steps

1. Ask your agent:

   > Make demo a GitHub runner for https://github.com/alice/app on Carrel.

   It calls `runner_create`:

   ```json
   { "machine": "demo", "provider": "github", "url": "https://github.com/alice/app" }
   ```

2. Run `token_command` from the answer on your computer. It asks GitHub for a registration token and pipes
   it into the install script on the machine over SSH:

   ```sh
   gh api -X POST repos/alice/app/actions/runners/registration-token --jq .token | ssh demo '...'
   ```

   The last line it prints is `Runner demo is online for https://github.com/alice/app`.

3. Pick the runner in a workflow of the repository:

   ```yaml
   jobs:
     build:
       runs-on: [self-hosted, carrel]
       steps:
         - run: echo "built on $(hostname) as $(whoami)"
   ```

## Verify

Push the workflow, and read the run:

```sh
gh run list --limit 1
gh run view --log | grep 'built on'
```

It says `built on demo as carrel-runner`. Jobs run as the user `carrel-runner`, without root.

## Roll back

> Remove the runner demo from Carrel.

Your agent calls `runner_delete` with the name again in `confirm`. Run the `token_command` of that answer on
your computer: it stops the runner on the machine and removes it from GitHub. The last line is
`Runner demo is removed.`

## If it fails

| What you see | Cause | Fix |
| --- | --- | --- |
| `The repository is public: a pull request from any fork could run code on this machine.` | The repository is public | Use a private one, or restrict fork pull request workflows and pass `allow_public` |
| `ssh: Could not resolve hostname demo: Temporary failure in name resolution` | `token_command` uses the machine's name, and your SSH alias is `demo.alice` | Change `ssh demo` to the alias in `ssh_short` |

## Limits

- The runner gets the label `carrel` beside `self-hosted`. Pass `labels` for others.
- An app deploys from a job on this runner as it does from a hosted one: see [Deploy an app](deploy-an-app.md).

## Related

- [Deploy an app](deploy-an-app.md)
- [`runner_create`](../reference/tools-apps.md#runner-create)
- [`runner_delete`](../reference/tools-apps.md#runner-delete)
