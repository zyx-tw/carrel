---
title: The plugin contract
description: What Carrel sends to a plugin, what the plugin must answer, and what Carrel does with each answer.
type: reference
audience: site admins
---

The contract is [`plugin.proto`](https://github.com/zyx-tw/carrel-plugins/blob/main/spec/v1/plugin.proto), revision 3.
An agent accepts revisions 1 to 3. [Write a plugin](write-a-plugin.md) has the steps.

## The calls

| Call | What the plugin does |
| --- | --- |
| `Describe` | Says its name, version, contract revision, operations, quota dimensions and kinds of objects |
| `Probe` | Says whether this node can run it, and if not, what is missing and how to fix it |
| `StartOperation` | Starts an operation, once for each key |
| `GetOperation` | Answers how the operation of a key is going. `NOT_FOUND` only for a key it never had |
| `Cancel` | Stops an operation that is not done |
| `ReportUsage` | Says what each object uses now. Revision 2 only |

Each call has 5 seconds. Longer work answers `running`, and Carrel asks again until it is done.

1. A member calls the tool `<plugin>_<operation>`.
2. Carrel checks the arguments, the machine's owner and the quota, and writes down the object.
3. It sends `StartOperation` to the node of the machine, with a key that is the same for the whole run.
4. It asks `GetOperation` until `done`, and shows `progress` and `message` to the member.
5. It adds the plugin's `result` to its own answer.

A read and a dry run have one call only, and must be `done` at once.

## Operations

| Field | Meaning |
| --- | --- |
| `params_schema` | A JSON Schema. Carrel checks each call against it. It may not declare `tenant`, `idempotency_key`, `dry_run`, `detail` or `wait_seconds`, and may not use `$ref` to the outside |
| `member` | Members may call it, on their own machines. The schema must require `machine`. Without this field, only admins may |
| `read_only` | It changes nothing |
| `dry_run` | The plugin can answer a dry run. Without it, Carrel answers by itself |
| `destructive`, `idempotent` | Hints for agents |
| `toolset` | Lists the tool in a group of Carrel's own too, such as `machines` |
| `stopped` | The machine must be off. Carrel shuts it down first and starts it again after. A guest that was not reporting before the shutdown is not waited for: the result says `"guest_wait": "skipped_not_reporting"`. With `dry_run` too, Carrel sends a dry run before the shutdown, and a refusal leaves the machine running. The plugin must refuse a start that does not say `"power_state": "stopped"`, but accept such a dry run |
| `rewinds` | The disk may go back to an older state. It needs `stopped` too |
| `confirm` | The call must repeat the object's name |
| `output_list`, `output_columns` | Which list in the result is a table, and its columns |

`params.machine` holds the machine's VMID, never its name. `StartRequest.machine` has the facts: `vmid`,
`allocation_id`, `kind`, `node`, `cpu`, `memory_mb`, `disk_gb`, `power_state` and `configuration`. A later machine can
have the same VMID, but never the same `allocation_id`.

When a plugin's tool has the name of one of Carrel's own, Carrel's own wins.

## Objects and quota

An object is something that stays, such as a snapshot. Carrel keeps a record of it and counts it.

| You declare | With |
| --- | --- |
| A quota dimension | `name`, `default_limit`, `unit`, a `title` for people, and `per_site` when it counts each site on its own |
| A kind of object | What one costs: `amount`, or `amount` times the machine's `cpu`, `memory_mb` or `disk_gb` |
| What an object blocks, in `holds` | `freeze`, `migrate`, `backfill` or `delete` of its machine |
| Whether it takes space on the node | `disk` |
| An operation Carrel runs by itself | `schedule`: the `operation` and its `interval_hours` |

The operation names its `object_kind`, its `object_effect` (`create`, `delete`, `use` or `list`), and in `object_param`
the argument that has the object's name.

- Each start has a `reservation`, the ID of the record. Refuse a `create`, `delete` or `use` without one.
- A dry run has an ID too, but no record. Do not treat it as an object.
- Carrel drops a record only with proof that there is no object: the first start was refused, a delete answered
  `not_found`, or the answer has `{"made_nothing": true}`. Any other failure keeps it.
- An object with no `delete` in `holds` goes away with its machine.

### Per site and on a schedule

Revision 3 adds 2 fields. A plugin may set them and still declare an older revision.

- `per_site` on a dimension: it counts each site on its own, as `disk_gb` does, and an admin can set a limit for one
  site. Without it, the dimension counts once per tenant.
- `schedule` on a kind: Carrel runs the named operation on each ready object of the kind, once every `interval_hours`
  (1 to 720) on each machine. The operation is a member `use` of the kind with no `confirm`, and needs no argument but
  `machine` and the object's name. One kind per plugin may have a schedule.

### Usage that changes

With revision 2, an object can cost what it really used, such as the hours of a job. Carrel asks `ReportUsage` every
5 minutes.

| Field | Meaning |
| --- | --- |
| `amount` | What it costs now, in place of the first estimate |
| `final` | It will not change any more, so Carrel stops asking |
| `outcome` | With `final`: `succeeded`, `failed` or `cancelled` |
| `fields` | At most 8 short facts for the owner, such as the state of a job. Never a secret |

A dimension with `period: "month"` starts at zero on the first of each month, in `period_time_zone`. Too much usage stops
nothing by itself: the next create is refused.

## Errors

| The plugin answers | Carrel does |
| --- | --- |
| `INVALID_ARGUMENT` or `FAILED_PRECONDITION` at the start | Takes it as proof that nothing ran, and shows your message to the member: say the cause and what to do |
| `UNAVAILABLE` | Asks again with the same key, for 10 minutes |
| `failed` with `error_code` `invalid`, `conflict`, `not_found`, `quota_exceeded`, `capacity_exhausted` or `unsupported` | Gives the member that code and your text |
| `failed` with another code, or none | Gives the member `plugin_failed` |
| `error_details`, a JSON object | Adds its keys to the error, such as `{"recovery": "revise_request"}` |

## Keys

Carrel sends the same key again after a restart of its own, and when an answer got lost. So:

1. Look for the key before any other check. If you know it, answer with that run.
2. Refuse a key that you know for another operation.
3. Write the run to `$STATE_DIRECTORY` before you change anything: a new file, synced, then renamed.
4. Keep the outcome of a run that is done.

A plugin that loses its keys may do the work twice.

## Work on a guest

- Use the Proxmox VE API, never `qm` or `pct`. A task of the API goes on when the plugin stops.
- Save the task's ID. After a restart, read the task by it.
- When the answer to the request got lost, look for a task of the same type from the same seconds. Send the request
  again only when there is none after 30 seconds.
- Change a guest's configuration with the `digest` of your read, so that you never overwrite another change.
- Do one thing at a time, unless you know that two cannot meet.

## How it runs on the node

Carrel writes the systemd units. The plugin cannot change them.

| What | Value |
| --- | --- |
| Socket | `/run/carrel/plugins/<name>.sock`, given to the plugin as file descriptor 3 |
| User | A new user for each start, who can write only `$STATE_DIRECTORY` |
| Settings | `/etc/carrel/plugins/<name>.env`, with `"env_file": true` |
| Network | None, or all with `"network": true` |
| Limits | 256 tasks, 512 MB of memory and one CPU, unless the site file says more |
| After a crash | It starts again after 5 seconds |

The agent uses no plugin when somebody other than root can write to the socket's directory or one above it.

## Related

- [Write a plugin](write-a-plugin.md)
- [The site file](../reference/site-file.md)
