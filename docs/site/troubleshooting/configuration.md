---
title: Configuration errors
description: What each message of carrel -check-config means, and how to fix it.
type: troubleshooting
audience: site admins
verified: v0.69.0, 2026-12-16
---

Run the check first. It reads the file, changes nothing and prints the first problem it finds:

```sh
pct exec 100 -- runuser -u carrel -- /usr/local/bin/carrel -check-config -config /etc/carrel/config.json
```

The reason is in `error`. After each fix, run the check again: there can be a second problem behind
the first.

## `json: unknown field`

- **Cause**: a key is misspelled, belongs to another section, or is newer than this release.
- **Fix**: find the key in [config.json](../reference/config.md) and compare the spelling and `since`.
- **Verify**: the check prints `{"configuration":"ok"}`.

## `invalid character`

- **Cause**: the file is not valid JSON. Most often there is a comma after the last value of a list or
  an object.
- **Fix**: `pct exec 100 -- python3 -m json.tool /etc/carrel/config.json` names the line and the column.
- **Verify**: that command prints the whole file.

## `domain is required`

- **Cause**: `domain` is missing. It has no default, because a wrong zone would name every machine
  after someone else.
- **Fix**: set `domain` to the DNS zone your site names hosts under.
- **Verify**: the check prints `{"configuration":"ok"}`.

## `origin must be a host under domain`

- **Cause**: the host in `origin` is outside `domain`, or is `domain` itself.
- **Fix**: use a name under it, such as `https://carrel.example.org` for `example.org`.
- **Verify**: the check prints `{"configuration":"ok"}`.

## `oidc.admin_groups and oidc.member_groups are required with issuer`

- **Cause**: `issuer` is set, and Carrel does not know which groups may sign in.
- **Fix**: set both lists under `oidc`. A site with no identity provider leaves out `issuer` instead.
- **Verify**: after the restart, sign in and call `whoami`. It shows your name and whether you are an
  admin.

## `a site with no public_address needs ssh_jump`

- **Cause**: with no public address, machines have no public SSH port, so there is no way in.
- **Fix**: set `"ssh_jump": true`, or set `public_address`.
- **Verify**: the check prints `{"configuration":"ok"}`.

## `theme`

- **Cause**: the message starts with `theme` when the theme is refused.
- **Fix**: [Themes](../operate/themes.md#errors) has every one of those messages.
- **Verify**: the check prints `{"configuration":"ok"}`.

## Carrel does not start after a change

- **Cause**: the restart ran with a configuration that the check refuses.
- **Fix**: read the reason with `pct exec 100 -- journalctl -u carrel -n 20`. To get the site back
  first, put your copy of the file back and restart, as
  [Change the configuration](../operate/change-the-configuration.md#roll-back) shows.
- **Verify**: `pct exec 100 -- systemctl is-active carrel` prints `active`.
