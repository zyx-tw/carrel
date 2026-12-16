---
title: Error codes
description: Every error code of the tools, what it means, and what to do about it.
type: reference
audience: everyone
---

A tool that fails answers with `"ok": false` and an `error`. Work that failed later has the same `error` inside
its `operation`, with `"state": "failed"`.

```json
{
  "ok": false,
  "error": {
    "code": "not_found",
    "message": "Machine not found in this tenant",
    "error_id": "2d3374c772250a93567bddb7c7b8f8ac"
  }
}
```

| Field | What it is |
| --- | --- |
| `code` | One of the codes below. Programs decide on this |
| `message` | The reason, for a person. Its words can change |
| `error_id` | Give it to an admin. `error_get` finds the log of this one call |
| `recovery` | What fixes it, when Carrel knows |
| `next_action` | In an operation: the tool to call next |

## Codes

{{error-codes}}

A code with no number in HTTP comes from a sign-in page, a link or an operation, and not from a call to
`/v1/tools`.

## Related

- [Tools](tools.md)
- [Use Carrel from a program](../use/automate.md)
- [Network and SSH problems](../troubleshooting/network-and-ssh.md)
