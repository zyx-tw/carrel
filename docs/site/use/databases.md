---
title: Run a PostgreSQL database
description: Make a database on a machine of its own, let other machines in without a password, and copy it to try things on.
type: task
audience: members
verified: v0.73.0, 2026-12-16
---

A database machine is a VM with PostgreSQL that is ready to use. Its data is on a disk of its own, so you can copy the
data without the rest of the machine.

## Before you begin

- [Connect your agent](connect.md), with a [saved key](saved-keys.md).
- Room in your quota for one machine and for its disk twice: `disk_gb` is the size of the system disk and of the data
  disk.

## Steps

1. Ask your agent for it:

   > Make a PostgreSQL database called app on a machine db on Carrel.

   The tool is `machine_create` with `"database": {"name": "app"}`. PostgreSQL installs itself at the first start, so the
   machine needs a minute or two after SSH works. `"application_status": "healthy"` in `machine_get` says that it is
   ready.

2. Let another of your machines in:

   > Let my machine web use the database on db with the role reader on Carrel.

   The tool is `database_access_update`. There is no password: `web` gets a certificate that lasts 24 hours and renews
   itself. Within a minute, `web` has the file `~/database-db-reader.env` with a `DATABASE_URL`.

3. A new role may do nothing yet. Log in to `db` and give it rights:

   ```sh
   set -a; . ~/database.env
   psql "$DATABASE_URL" -c 'grant select on all tables in schema public to reader'
   ```

   `~/database.env` has the password of the owner, `app`.

## Verify

On `web`, with `postgresql-client` installed:

```sh
set -a; . ~/database-db-reader.env
psql "$DATABASE_URL" -c 'select current_user'
```

It prints `reader`.

## Copy a database to try things on

> Make a copy of my database db called try on Carrel.

The tool is `machine_create` with `"database": {"branch_of": "db"}`. The new machine has the data of this moment and a
password of its own in `~/database.env`. What you change there does not change `db`, which keeps running.

The copy has nothing else from `db`: no packages, no changes in `/etc/postgresql`, and no machine that you let in.

## Roll back

`database_access_update` with `revoke` closes the database to a machine within 15 seconds. The machine's
`database-db-reader.env` goes away.

Deleting the machine deletes the database. [Turn on daily backups](snapshots-and-backups.md) first if you want the data
back later.

## Limits

- A copy is possible up to 100 GiB of data, and only on a site with ZFS storage.
- A machine with `"network_access": "restricted"` also needs an [allowed connection](networks.md#let-only-one-machine-in)
  to port 5432.

## If it fails

| What you see | Do this |
| --- | --- |
| `~/database.env` does not exist | PostgreSQL is still installing. Wait until `application_status` is `healthy` |
| `permission denied for table` | The role has no rights yet: step 3 |
| `needs ZFS guest storage` | The site cannot copy a database. Use `pg_dump` and a new database |

## Related

- [Private networks](networks.md)
- [Snapshots and backups](snapshots-and-backups.md)
- [Give an app a database](app-database.md)
