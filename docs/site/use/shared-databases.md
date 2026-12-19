---
title: Use a shared database
description: Get a Postgres database on the site's shared database machine, without a machine of your own.
type: task
audience: members
verified: v0.82.0, 2026-12-19
---

Get a Postgres database on the site's shared database machine. You need no database machine of your own,
and the site keeps a dump of it every night. A machine or an app you let in logs in with a certificate, as on
a [database machine](databases.md) of your own.

## Before you begin

- The site has a shared database machine. Without one, `database_create` answers `unsupported`.
- A VM that uses the database, or an [app](deploy-an-app.md). The examples call the app `site`.

## Steps

1. Ask your agent:

   > Create a 2 GB database called shop on Carrel, and let my app site use it.

   The tools are `database_create`, then `database_access_update`:

   ```json
   { "name": "shop", "gb": 2 }
   ```

   ```json
   { "database": "shop", "grant": [{ "app": "site" }] }
   ```

   Name a machine instead with `{ "machine": "web" }`.

2. Wait about a minute. The machine gets its certificate and `~/database-<host>-t<n>_shop.env`. An app
   restarts with `DATABASE_URL`.

## Verify

> List my databases on Carrel.

`database_list` shows the database `ready`, the space it uses and the machines let in. On the machine, run:

```sh
. ~/database-*-shop.env && psql "$DATABASE_URL" -c 'select current_user'
```

It prints the role, such as `t5_shop`. The role owns the database and may create tables in it.

## Restore a nightly dump

> Restore my database shop from last night's dump on Carrel.

`database_rollback` takes a dump that `database_list` shows. It ends the database's sessions first, then
replaces all of its data. The host keeps the last 7 dumps.

## Delete the database

> Delete my database shop on Carrel.

`database_delete` drops the database and its dumps, and takes it from every app it was bound to. Name the
database again in `confirm`.

## Limits

- `gb` (1 to 20) counts toward your `disk_gb`. Over it, the role cannot log in until the database is under it
  again. Delete data, or create a larger database and move to it.
- A tenant has at most 10 shared databases, and a database at most 20 machines let in.
- Each database has one role, its own. Grant other roles nothing: there is no `role` here.

## Problems

| What you see | What to do |
| --- | --- |
| `unsupported` from `database_create` | The site has no shared database machine. Ask the site's admin, or create a [database machine](databases.md) |
| `state` is `over_limit` | Delete data until the database is under `gb` |
| `restore.state` is `failed` | Read `restore.error`, then try another dump |

## For admins

Make a database machine with `machine_create` and `database`, in a tenant of your own, and name it in
`config.json`:

```json
"shared_database": { "tenant": "root", "machine": "pg" }
```

Restart carrel. Give the machine a data disk large enough for the databases and their dumps, and back the
machine up with the [backup plugin](../operate/install-plugins.md). Carrel opens port 5432 of that machine
to each tenant that has a shared database.

## Related

- [Database machines](databases.md)
- [Give an app a database](app-database.md)
