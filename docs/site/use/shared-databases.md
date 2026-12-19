---
title: Use a shared database
description: Get a Postgres database on the site's shared database machine, without a machine of your own.
type: task
audience: members
verified: v0.82.0, 2026-12-19
---

Get a Postgres database on the site's shared database machine. You need no database machine of your own,
and the site keeps a dump of it once a day. A machine or an app you let in logs in with a certificate, as on
a [database machine](databases.md) of your own.

## Before you begin

- The site has a shared database machine. Without one, `database_create` answers `unsupported`.
- A VM that uses the database, or an [app](deploy-an-app.md). The examples call the app `site`.

## Steps

1. Ask your agent:

   > Create a 2 GB database called shop on Carrel, and let my app site use it.

   The tools are `database_create`, then `access_update`:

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
. ~/database-*_shop.env && psql "$DATABASE_URL" -c 'select current_user'
```

It prints the role, such as `t5_shop`. The role owns the database and may create tables in it. Debian images
have no `psql`: install it with `sudo apt install postgresql-client`.

## Connect from your own computer

The database port is open only to the machines you let in. From your computer, run `psql` on one of them
over SSH:

```sh
ssh web.example '. ~/database-*_shop.env && psql "$DATABASE_URL" -c "select now()"'
```

## Restore a daily dump

> Restore my database shop from yesterday's dump on Carrel.

`database_rollback` takes a dump that `database_list` shows, and the database's name again in `confirm`:

```json
{ "database": "shop", "dump": "20261219T130549Z", "confirm": "shop" }
```

The host ends the database's sessions, then puts the dump in a new database in place of the old one.
Tables made after the dump are gone. `database_list` shows `restore.state` as `done` within a few minutes.

The host takes the first dump a minute after `database_create`, then one each night, and keeps the last 7.

## Delete the database

> Delete my database shop on Carrel.

`database_delete` drops the database and its dumps, and takes it from every app it was bound to. Name the
database again in `confirm`.

## Limits

- `gb` (1 to 20) counts toward your `disk_gb`. Over it, the role cannot log in. Raise it with `database_update`,
  delete data, then lower it again.
- A tenant has at most 10 shared databases, and a database at most 20 machines let in.
- Each database has one role, its own. Grant other roles nothing: there is no `role` here.

## Problems

| What you see | What to do |
| --- | --- |
| `unsupported` from `database_create` | The site has no shared database machine. Ask the site's admin, or create a [database machine](databases.md) |
| `state` is `over_limit`, and `psql` says `pg_hba.conf rejects connection` | Raise `gb` with `database_update`, wait a minute, log in and delete data |
| `gb must be at most 20` | Ask for 20 or less, or split the data over two databases |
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
