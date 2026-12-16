---
title: Environment sets
description: Keep the secrets of your apps in one place, and give the same ones to more than one app.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

An environment set is a list of variables with a name. The apps you choose get the values. Carrel seals
them for those apps, so it cannot read them itself, and no tool ever shows a value.

## Before you begin

- [An app](deploy-an-app.md) on a machine. The examples call it `site`.
- The values in a file called `.env`, one `KEY=VALUE` on each line.

> [!TIP]
> For a cloud key, see if the service accepts sign-in from GitHub Actions (OIDC). AWS and Google Cloud do.
> Then there is no key to keep.

## Steps

1. Ask your agent to make the set and let the app read it:

   > Make an environment set called shared on Carrel and let the app site read it.

   It calls `env_upload` with `{ "env": "shared" }`, then `env_access_update`:

   ```json
   { "env": "shared", "grant": ["site"] }
   ```

2. Ask for an upload line, and run it yourself in the directory of the `.env` file:

   > Give me the upload line for the set shared.

   The line works once, for 15 minutes. Do not paste the values into the chat.

The app restarts with the values in less than a minute. To change one, upload the whole file again: it
replaces the set.

## Verify

> Show my environment sets on Carrel.

`env_list` shows the names of the variables, and `"state": "current"` for each app that has the newest
values.

## Roll back

To take the values from an app, use `env_access_update` with `revoke`. To remove the set, `env_delete`
takes its name again in `confirm`. The apps restart without the values.

## If it fails

| What you see | Do this |
| --- | --- |
| `waiting_for_upload` for an app | You let it in after the last upload. Upload the file again |
| `PORT is set by the platform` | Take `PORT` and `HOME` out of the file |
| `Unknown, used or expired link` | Ask for a new upload line |
| `key_changed` for an app | Its machine was made again. Compare the fingerprint in `app_get` with `journalctl -u carrel-deployd@site` on the machine, give it to `env_trust`, and upload again |

## Related

- [`env_upload`](../reference/tools-apps.md#env-upload)
- [`env_access_update`](../reference/tools-apps.md#env-access-update)
