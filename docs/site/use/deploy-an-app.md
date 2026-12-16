---
title: Deploy an app from a repository
description: Link a branch to a machine, so every push goes live, and a version that does not start is undone.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

Carrel runs your app on your machine as a service that starts at boot. When you push, it builds the new
version, starts it, and checks that it answers. If it does not, the version before comes back.

## Before you begin

- [A machine](create-a-machine.md) with what your app needs to run. The examples call it `demo`.
- An app that answers HTTP on the port in the variable `PORT`. It stays in the foreground, and
  `http://127.0.0.1:<port>/` answers with a status below 500.
- A Git repository that the machine can reach.

## Steps

1. Ask your agent, with the command that starts the app:

   > Deploy the branch main of git@git.example.org:alice/site.git to demo on Carrel as site. It
   > starts with "node server.js" on port 8080. Build it on the machine.

   It calls `app_create`:

   ```json
   {
     "machine": "demo", "name": "site", "repo": "git@git.example.org:alice/site.git",
     "branch": "main", "mode": "pull", "port": 8080, "start": "node server.js"
   }
   ```

   `build` is a command to run before the start, such as `npm ci && npm run build`.

2. Let your agent run the `install` line from the answer on the machine, with the `agent_token` on its
   standard input. Carrel shows the token only once.

3. For a private repository, ask for the app's deploy key and add it to the repository, read-only:

   > Show the deploy key of the app site.

4. [Publish the port](publish-a-web-service.md) when people should open it.

From now on, push. The machine looks at the branch every minute. To deploy in seconds, let the
repository call `webhook_url` from the answer on every push.

## Verify

> Show the app site on Carrel.

`app_get` shows `"agent": "connected"`, and your commit under `releases` with `"state": "live"`.

## Let GitHub or GitLab build it

Leave `mode` out, and give `repo` as `owner/name` or the address of a GitLab project. The answer then also
has a `workflow`. Commit it to the path in `workflow_path`. The build runs there, and the repository
holds no secret of Carrel. The site must have a public address.

## Secrets

Write them on the machine, in `/srv/apps/<app>/env`, one `KEY=VALUE` on each line. To give the same ones
to more than one app, use an [environment set](environment-sets.md).

## Roll back

> Roll the app site back on Carrel.

`app_rollback` starts the version before. `app_deploy` starts any version that `app_get` shows.

To end the link, `app_delete` takes the name again in `confirm`. The app keeps running on the machine.

## If it fails

| What you see | Do this |
| --- | --- |
| `health check on port 8080 failed: no answer; previous release restored` | Read `log` of that release in `app_get`. Check that the app uses `PORT` |
| `the deploy was cut short` in the `error` of a release | The machine or `carrel-deployd` stopped during the deploy. Carrel tries it again by itself, up to 3 times in all. After that, start it with `app_deploy` |
| No release after 2 minutes | The machine cannot read the repository. Check the deploy key and the branch |
| `deploy_key_note` in `app_get` | The machine lost its deploy key and made a new one. For a private repository, replace the old key with the new `deploy_key` |
| `No previous release to roll back to` | The newest one is still starting, or it is the only one |
| `"agent": "agent_offline"` | The machine is off, or `carrel-deployd` stopped: `systemctl status carrel-deployd@site` |
| `does not match pattern` for `repo` | Use an `https://` or `ssh://` address, or `user@host:path` |

`app_logs_get` shows what the running app prints.

## Related

- [`app_create`](../reference/tools-apps.md#app-create)
- [Environment sets](environment-sets.md)
- [Services that sleep](services.md), for a container image
