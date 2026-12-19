# Documentation standard

The documentation is at `https://carrel.zyx.tw/docs`. Its pages are the Markdown files in `docs/site`,
and `docs/site/nav.json` is their order. This file says what a page needs before it is merged.

It was written on 2026-12-16 from the documentation of Cloudflare, GitLab, Tailscale, Proxmox and
Vercel ([#1752](https://github.com/zyx-tw/carrel/issues/1752)).

## A page has one type

| Type | It answers | Sections, in this order |
| --- | --- | --- |
| `overview` | Where do I start? | Links by reader |
| `concept` | How does it work? | The idea, Limits, Related |
| `task` | How do I do it? | Before you begin, numbered steps, Verify, Roll back, Limits, If it fails, Related |
| `reference` | What are the exact names and values? | Tables from the code, Related |
| `troubleshooting` | What does this message mean? | One section per message: Cause, Fix, Verify |

A task page that deletes something has "Delete ..." in place of "Roll back", and says what does not
come back. Leave out Limits or "If it fails" when there is nothing to say.

Themes is a task page with its reference in it, because a person who writes a theme needs both at once.

## Front matter

```yaml
title: Change the configuration
description: One sentence. It is under the title, in search engines and in llms.txt.
type: task
audience: site admins
verified: v0.69.0, 2026-12-16
```

- `audience` is `members`, `site admins` or `everyone`.
- `verified` is the release and the day on which somebody ran every step. Only `task` and
  `troubleshooting` pages have it.

## Run it before you publish it

1. Run every command and every tool call of the page, in order, on the nested test site. Never on a
   production site.
2. Make each error in the page happen, and copy its message from the output.
3. Run the rollback.
4. Write the release and the day in `verified`.

Run the steps on a nested test site: a Carrel install inside a machine with `nested_virt`. Pages that
need names and certificates also need a DNS provider for that site.

A page whose steps did not run has no `verified`, and the tests refuse it.

## Generated parts

Names, types, defaults and limits come from the code, so they cannot fall behind it. Put one of these
on a line of its own:

| Part | What it prints |
| --- | --- |
| `{{config-keys}}` | Every key of `config.json` |
| `{{theme-keys}}`, `{{theme-fonts}}`, `{{theme-builtin zyx}}` | The theme file's keys, the fonts, a built-in theme |
| `{{tool-index}}`, `{{tools core}}` | Every MCP tool, or the arguments of one group |
| `{{http-routes}}` | The HTTP addresses |
| `{{images}}`, `{{sizes}}` | Images and sizes |
| `{{error-codes}}` | The error codes of the tools |
| `{{version}}` | This release. It also works inside a sentence |

The explanation of a config key is in `configGroups` in `internal/carrel/docs_reference.go`. A new key
without one fails the tests.

## Writing

- English, in short sentences. Say "you", and start each step with a verb.
- One name for one thing, on every page.
- No dashes or interpuncts as punctuation.
- Use `example.org` names and documentation addresses, never a real site's.
- Say what a reader sees after a step, when it is not obvious.
- A picture has a text that says what is in it. Show light and dark when the colors matter.
- `> [!WARNING]` goes before the step it is about.

## Links and addresses

- Link to the Markdown file with a relative path. The site turns it into an address, and the link also
  works on GitHub.
- An address never dies. When a section moves, add its old address to `docs/site/moved.json`:
  `"operator-handbook#themes": "operate/themes"`. Point it at the page where the text is now, never at
  another moved address.

## Documentation follows releases

The documentation is in the binary and has the version of that binary. Three rules follow:

1. A change to what people see or type changes its page in the same pull request.
2. The public site shows the newest release. The release workflow updates it, and nobody does it by hand.
3. A correction to the text alone goes out as a patch release: give the pull request the title
   `fix(docs): ...`.

There is one version of the documentation. A key or a tool that came later says `since`, and a task
page says what an older release does with it under Roll back.

## Checks

`go test ./internal/carrel -run 'Docs|Reference|ThemesPage|Handbook'` checks:

- the sections and the front matter of each type;
- every link, heading and picture;
- every old address;
- that the references have every key and every tool;
- that the error messages on the Themes page are the real ones.
