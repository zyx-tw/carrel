---
title: How requests work
description: What an answer of Carrel means, what your quota counts, and what happens when you lose the connection.
type: concept
---

You ask your agent, and it calls a tool. You do not need this page for that. It helps when an answer is not clear, or
when you write a program that calls the tools.

## A change is an operation

A call that changes something starts an operation, and waits up to 55 seconds for it. Most finish in that time.

| What the answer says | What it means |
| --- | --- |
| `"done": true` with a `result` | It worked. You need no other call |
| `"done": true` with an `error` | It did not work. `recovery` says what to do |
| `"done": false` | It still runs. `operation_get` with the ID waits for the rest |

- Closing your client does not stop an operation. `operation_list` finds the ones you left.
- `operation_cancel` ends one that has changed nothing yet.
- `operation_retry` goes on after a problem of the site. After a mistake in the request, send a new request.
- With the same `idempotency_key`, a request that you send twice runs once.

## Look before you change

Many tools take `dry_run`. They check your quota and the room on the nodes, and change nothing. For several machines at
once, with their connections and addresses, `deployment_plan` shows what `deployment_apply` would do.

A preview reserves nothing. When somebody takes the room in the meantime, the real request fails.

## Short answers

Answers are short, because your agent reads each one. With `"detail": "full"` you get everything.

- `ready` means that SSH works and the first start is over. It says nothing about your program.
- `not_checked` means that nobody tested your program. `health_checks` in `machine_create` tests it.
- `routing_configured` means that the address leads to your machine. Open it to see whether your program answers.
- `memory_mb` is in MiB, and `disk_gb` in GiB.

## What your quota counts

- **A machine counts also when it is off or paused.** Delete it, make it smaller or
  [freeze it](../use/change-a-machine.md#freeze-a-machine-you-do-not-need-now) to get the room back.
- **Each machine takes a public port for SSH.** One made with `"public_ssh": false` takes none. You reach it through the
  jump host, when the site has one.
- **A snapshot counts what only it holds.** That is little at first, and grows as the disk changes. On some sites, it
  counts as the whole disk.
- **A daily backup counts as 7 times the disk.**
- **A quota is a limit and not a promise.** A node also needs room for the machine.
- **A plugin can count its own things**, such as GPU hours. Ask for more of one as of any other quota: `request_create`
  with kind `quota` and the name `quota_get` lists in `plugin_dimensions`, or Request more on the console. An admin
  decides each one. An admin can also set such a limit with `quota_update`, or Change limits on the console, and clear
  it with an `amount` of `null` (a blank field), so the tenant follows the plugin's default again.

When a higher limit ends, your machines keep running. You cannot make new ones until you are below the limit again.

## Pause or shut down

| | Memory | After a power cut | Counts in the quota |
| --- | --- | --- | --- |
| Pause | Kept | Lost | Yes |
| Shut down | Lost | Nothing to lose | Yes |

Only virtual machines can pause. `stop` is like pulling the plug: use it when `shutdown` does not work.

## When you leave

Some sites stop the machines of people who left. 30 days after your account ends, or is moved to the group of former
members, Carrel stops your machines and closes your tenant. The disks stay, and an admin can open it again. The same is
true for a project when none of its members is left. Copy what you need before that.

## Limits

- A plan never tests the first start, the packages or the network of a machine.
- An admin of the site can read the disks of every machine. Encrypt what they must not see.

## Related

- [How Carrel works](how-carrel-works.md)
- [Core tools](../reference/tools-core.md)
- [Error codes](../reference/errors.md)
