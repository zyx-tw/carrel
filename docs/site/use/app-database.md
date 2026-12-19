---
title: Give an app a database
description: Bind an app to a database machine, so the app gets DATABASE_URL and restarts with it.
type: task
audience: members
verified: v0.82.0, 2026-12-19
---

Bind an [app](deploy-an-app.md) to a [database machine](databases.md). Carrel lets the app's machine in with a
certificate, and the app gets `DATABASE_URL` in its environment. There is no password to copy.

## Before you begin

- An app linked with `app_create`. The examples call it `site`.
- A database machine. The examples call it `db`.
- The app runs as the machine's own account, `user`, which the install line does by default.

## Steps

1. Ask your agent:

   > Let my app site use the database on db on Carrel.

   The tool is `database_access_update`:

   ```json
   { "machine": "db", "grant": [{ "app": "site" }] }
   ```

   Add `"role"` to log in as another role than the database's own user.

2. Wait about a minute. The app's machine gets its certificate, then the app restarts with `DATABASE_URL`.

## Verify

> Show the app site on Carrel.

`app_get` shows `"database": {"machine": "db", "role": "app", "state": "bound"}`. In the app, read
`process.env.DATABASE_URL` or its equal in your language, and run `select current_user`.

## Roll back

> Stop letting the app site use the database on db on Carrel.

`database_access_update` with `"revoke": [{ "app": "site" }]` takes the certificate and the variable away. The app
restarts without them.

## Limits

- An app uses one database and one role. Revoke it before you bind another.
- A value of the same name in an [environment set](environment-sets.md) wins over the bound `DATABASE_URL`.

## If it fails

| What you see | Do this |
| --- | --- |
| `"error": "carrel-deployd on the machine predates database binding ..."` in `app_get` | Run the command the error names on the machine. It updates `carrel-deployd` and keeps the app's token |
| `"state": "not_let_in"` | The grant was revoked by machine. Grant it again with `app` |
| `connection refused` in the app | The app's machine cannot reach port 5432: see [databases](databases.md#limits) |

## Related

- [Run a PostgreSQL database](databases.md)
- [Deploy an app](deploy-an-app.md)
